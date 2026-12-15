package transaction

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/authz"
	finnyMiddleware "github.com/MrJamesThe3rd/finny/internal/http/middleware"
	"github.com/MrJamesThe3rd/finny/internal/httputil"
	"github.com/MrJamesThe3rd/finny/internal/transaction"
)

type Handler struct {
	svc *transaction.Service
}

func NewHandler(svc *transaction.Service) *Handler {
	return &Handler{svc: svc}
}

func (h *Handler) Routes(r chi.Router) {
	read := finnyMiddleware.RequirePermission(authz.Perm("transactions", "read"))
	update := finnyMiddleware.RequirePermission(authz.Perm("transactions", "update"))

	r.With(finnyMiddleware.RequirePermission(authz.Perm("transactions", "create"))).Post("/", h.create)
	r.With(read).Get("/", h.list)
	r.With(read).Get("/{id}", h.get)
	r.With(finnyMiddleware.RequirePermission(authz.Perm("transactions", "delete"))).Delete("/{id}", h.delete)
	// Both writes can change the status; allowStatus checks the one it moves to.
	r.With(update).Patch("/{id}/status", h.updateStatus)
	r.With(update).Patch("/status", h.updateStatuses)
	r.With(finnyMiddleware.RequirePermission(authz.Perm("transactions", "delete"))).Post("/delete", h.deleteMany)
	r.With(update).Patch("/{id}", h.update)
}

// allowStatus checks the caller may move a transaction to status. It is
// applied to BOTH status-writing paths: PATCH /{id} infers a status from the
// no_invoice flag, so gating only PATCH /{id}/status leaves the policy
// bypassable. PATCH /{id} calls it only when the inferred status differs from
// the stored one. Writes the error response and returns false when the caller
// may not proceed.
func allowStatus(w http.ResponseWriter, r *http.Request, status transaction.Status) bool {
	return finnyMiddleware.Authorize(w, r, authz.StatusPerm(string(status)))
}

type createTransactionRequest struct {
	Amount      int64            `json:"amount"      validate:"required,ne=0"`
	Type        transaction.Type `json:"type"        validate:"required,oneof=income expense"`
	Description string           `json:"description" validate:"required"`
	Date        time.Time        `json:"date"        validate:"required"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req createTransactionRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}
	if !httputil.Validate(w, req) {
		return
	}

	tx, err := h.svc.Create(r.Context(), transaction.CreateParams{
		Amount:      req.Amount,
		Type:        req.Type,
		Status:      transaction.StatusComplete,
		Description: req.Description,
		Date:        req.Date,
	})
	if err != nil {
		slog.Error("failed to create transaction", "error", err)
		httputil.InternalError(w)
		return
	}

	httputil.WriteJSON(w, http.StatusCreated, toResponse(tx))
}

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

// list returns one page of the organization's transactions, newest first by
// default, with the count and totals of everything the filters match.
//
// Malformed parameters are a 400. They used to be dropped silently, which
// returned an unfiltered list to a client that believed it had filtered.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	filter := transaction.ListFilter{
		Query:  strings.TrimSpace(q.Get("q")),
		Sort:   transaction.SortNewest,
		Limit:  defaultPageSize,
		Offset: 0,
	}

	if s := q.Get("status"); s != "" {
		v := transaction.Status(s)
		switch v {
		case transaction.StatusDraft, transaction.StatusPendingInvoice, transaction.StatusComplete, transaction.StatusNoInvoice:
			filter.Status = &v
		default:
			httputil.BadRequest(w, "Invalid status.")
			return
		}
	}

	if s := q.Get("start_date"); s != "" {
		t, err := time.Parse(time.DateOnly, s)
		if err != nil {
			httputil.BadRequest(w, "Invalid start_date; expected YYYY-MM-DD.")
			return
		}

		filter.StartDate = &t
	}

	if s := q.Get("end_date"); s != "" {
		t, err := time.Parse(time.DateOnly, s)
		if err != nil {
			httputil.BadRequest(w, "Invalid end_date; expected YYYY-MM-DD.")
			return
		}

		// The whole day is in range: dates are timestamps, and comparing with
		// midnight would drop anything recorded later on the end date.
		endOfDay := t.AddDate(0, 0, 1).Add(-time.Microsecond)
		filter.EndDate = &endOfDay
	}

	if s := q.Get("sort"); s != "" {
		filter.Sort = transaction.Sort(s)
		if !filter.Sort.Valid() {
			httputil.BadRequest(w, "Invalid sort; expected newest, oldest, largest or smallest.")
			return
		}
	}

	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxPageSize {
			httputil.BadRequest(w, fmt.Sprintf("Invalid limit; expected 1 to %d.", maxPageSize))
			return
		}

		filter.Limit = n
	}

	if s := q.Get("offset"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			httputil.BadRequest(w, "Invalid offset; expected 0 or more.")
			return
		}

		filter.Offset = n
	}

	txs, err := h.svc.List(r.Context(), filter)
	if err != nil {
		slog.Error("failed to list transactions", "error", err)
		httputil.InternalError(w)
		return
	}

	summary, err := h.svc.Summarize(r.Context(), filter)
	if err != nil {
		slog.Error("failed to summarize transactions", "error", err)
		httputil.InternalError(w)
		return
	}

	httputil.WriteJSON(w, http.StatusOK, pageResponse{
		Items:   toResponseList(txs),
		Total:   summary.Count,
		Income:  summary.Income,
		Expense: summary.Expense,
	})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.BadRequest(w, "Invalid transaction ID.")
		return
	}

	tx, err := h.svc.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, transaction.ErrNotFound) {
			httputil.NotFound(w)
			return
		}
		slog.Error("failed to get transaction", "id", id, "error", err)
		httputil.InternalError(w)
		return
	}

	httputil.WriteJSON(w, http.StatusOK, toResponse(tx))
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.BadRequest(w, "Invalid transaction ID.")
		return
	}

	if err := h.svc.Delete(r.Context(), id); err != nil {
		if errors.Is(err, transaction.ErrNotFound) {
			httputil.NotFound(w)
			return
		}
		slog.Error("failed to delete transaction", "id", id, "error", err)
		httputil.InternalError(w)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type updateTransactionRequest struct {
	Description *string           `json:"description,omitempty"`
	Amount      *int64            `json:"amount,omitempty"`
	Type        *transaction.Type `json:"type,omitempty"`
	Date        *time.Time        `json:"date,omitempty"`
	NoInvoice   *bool             `json:"no_invoice,omitempty"`
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.BadRequest(w, "Invalid transaction ID.")
		return
	}

	var req updateTransactionRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}

	tx, err := h.svc.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, transaction.ErrNotFound) {
			httputil.NotFound(w)
			return
		}
		slog.Error("failed to get transaction", "id", id, "error", err)
		httputil.InternalError(w)
		return
	}

	hadDescription := tx.Description != ""

	if req.Description != nil {
		tx.Description = *req.Description
	}
	if req.Amount != nil {
		tx.Amount = *req.Amount
	}
	if req.Type != nil {
		tx.Type = *req.Type
	}
	if req.Date != nil {
		tx.Date = *req.Date
	}

	previous := tx.Status
	tx.Status = patchedStatus(tx, hadDescription, req.NoInvoice)

	// Only a status that changes is a status being set: re-saving a row whose
	// status the caller could not set themselves is not a transition.
	if tx.Status != previous && !allowStatus(w, r, tx.Status) {
		return
	}

	if err := h.svc.Update(r.Context(), tx); err != nil {
		slog.Error("failed to update transaction", "id", id, "error", err)
		httputil.InternalError(w)
		return
	}

	httputil.WriteJSON(w, http.StatusOK, toResponse(tx))
}

// patchedStatus is the status PATCH /{id} leaves tx in, once the request's
// fields have been applied to it. It re-infers only when an input to inference
// changed, so a status set by hand through PATCH /{id}/status survives a save
// that does not touch those inputs:
//
//   - no_invoice that differs from the current state (true only when the status
//     is no_invoice) sets no_invoice, or re-infers when it was cleared. Absent
//     or unchanged, it changes nothing, and a no_invoice row stays no_invoice.
//   - description re-infers only when it goes from empty to non-empty or back,
//     the only part of it inference reads.
//
// The document is an input too, but PATCH cannot change it: attaching and
// detaching set the status in the store.
func patchedStatus(tx *transaction.Transaction, hadDescription bool, noInvoice *bool) transaction.Status {
	wasNoInvoice := tx.Status == transaction.StatusNoInvoice

	switch {
	case noInvoice != nil && *noInvoice != wasNoInvoice:
		if *noInvoice {
			return transaction.StatusNoInvoice
		}

		return inferStatus(tx)
	case wasNoInvoice:
		return tx.Status
	case (tx.Description != "") != hadDescription:
		return inferStatus(tx)
	default:
		return tx.Status
	}
}

// inferStatus derives a status from the description and the document alone.
func inferStatus(tx *transaction.Transaction) transaction.Status {
	switch {
	case tx.Description != "" && tx.DocumentID != nil:
		return transaction.StatusComplete
	case tx.Description != "":
		return transaction.StatusPendingInvoice
	default:
		return transaction.StatusDraft
	}
}

type updateStatusRequest struct {
	Status transaction.Status `json:"status" validate:"required,oneof=draft pending_invoice complete no_invoice"`
}

func (h *Handler) updateStatus(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httputil.BadRequest(w, "Invalid transaction ID.")
		return
	}

	var req updateStatusRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}
	if !httputil.Validate(w, req) {
		return
	}

	if !allowStatus(w, r, req.Status) {
		return
	}

	if err := h.svc.UpdateStatus(r.Context(), id, req.Status); err != nil {
		if errors.Is(err, transaction.ErrNotFound) {
			httputil.NotFound(w)
			return
		}
		slog.Error("failed to update transaction status", "id", id, "error", err)
		httputil.InternalError(w)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// The 500 in the tags is transaction.MaxBulkIDs: validator tags need a literal.
type bulkStatusRequest struct {
	IDs    []uuid.UUID        `json:"ids"    validate:"required,min=1,max=500"`
	Status transaction.Status `json:"status" validate:"required,oneof=draft pending_invoice complete no_invoice"`
}

// updateStatuses sets one status on many transactions under the same rules as
// updateStatus: the same permission, and a missing id changes nothing.
func (h *Handler) updateStatuses(w http.ResponseWriter, r *http.Request) {
	var req bulkStatusRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}
	if !httputil.Validate(w, req) {
		return
	}

	if !allowStatus(w, r, req.Status) {
		return
	}

	if err := h.svc.UpdateStatuses(r.Context(), req.IDs, req.Status); err != nil {
		writeBulkError(w, err, "failed to update transaction statuses")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type bulkDeleteRequest struct {
	IDs []uuid.UUID `json:"ids" validate:"required,min=1,max=500"`
}

// deleteMany soft-deletes many transactions, as delete does one. POST rather
// than DELETE because some proxies and clients drop a DELETE's body.
func (h *Handler) deleteMany(w http.ResponseWriter, r *http.Request) {
	var req bulkDeleteRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}
	if !httputil.Validate(w, req) {
		return
	}

	if err := h.svc.DeleteMany(r.Context(), req.IDs); err != nil {
		writeBulkError(w, err, "failed to delete transactions")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeBulkError(w http.ResponseWriter, err error, logMessage string) {
	if notFound, ok := errors.AsType[*transaction.NotFoundError](err); ok {
		httputil.TransactionsNotFound(w, notFound.IDs)
		return
	}

	slog.Error(logMessage, "error", err)
	httputil.InternalError(w)
}
