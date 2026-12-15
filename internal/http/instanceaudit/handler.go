// Package instanceaudit serves the instance audit log to the instance admin.
package instanceaudit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/httputil"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit"
)

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

// Lister reads the log; *instanceaudit.Log is the real one.
type Lister interface {
	List(ctx context.Context, f instanceaudit.Filter) (instanceaudit.Page, error)
}

type Handler struct {
	log Lister
}

func NewHandler(log Lister) *Handler {
	return &Handler{log: log}
}

// Routes registers the read endpoint. The router mounts it behind
// RequireAdmin: the log names users across every organization.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/", h.list)
}

type entryResponse struct {
	ID            uuid.UUID       `json:"id"`
	ActorUserID   uuid.UUID       `json:"actor_user_id"`
	ActorUsername *string         `json:"actor_username"`
	Action        string          `json:"action"`
	SubjectType   string          `json:"subject_type"`
	SubjectID     uuid.UUID       `json:"subject_id"`
	Detail        json.RawMessage `json:"detail"`
	At            time.Time       `json:"at"`
}

type pageResponse struct {
	Items []entryResponse `json:"items"`
	Total int             `json:"total"`
}

var subjectTypes = map[string]bool{
	instanceaudit.SubjectUser:         true,
	instanceaudit.SubjectOrganization: true,
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	f, msg := parseFilter(r)
	if msg != "" {
		httputil.BadRequest(w, msg)
		return
	}

	page, err := h.log.List(r.Context(), f)
	if err != nil {
		slog.Error("failed to list instance audit log", "error", err)
		httputil.InternalError(w)

		return
	}

	resp := pageResponse{Items: make([]entryResponse, len(page.Entries)), Total: page.Total}
	for i, e := range page.Entries {
		item := entryResponse{
			ID:          e.ID,
			ActorUserID: e.ActorUserID,
			Action:      string(e.Action),
			SubjectType: e.SubjectType,
			SubjectID:   e.SubjectID,
			Detail:      e.Detail,
			At:          e.At.UTC(),
		}
		if e.ActorUsername != "" {
			item.ActorUsername = &e.ActorUsername
		}

		if len(item.Detail) == 0 {
			item.Detail = json.RawMessage("null")
		}

		resp.Items[i] = item
	}

	httputil.WriteJSON(w, http.StatusOK, resp)
}

// parseFilter reads the query string, or says what is wrong with it.
func parseFilter(r *http.Request) (instanceaudit.Filter, string) {
	q := r.URL.Query()
	f := instanceaudit.Filter{Limit: defaultPageSize}

	if s := q.Get("subject_type"); s != "" {
		if !subjectTypes[s] {
			return f, "Invalid subject_type; expected user or organization."
		}

		f.SubjectType = s
	}

	for name, dst := range map[string]*uuid.UUID{"subject_id": &f.SubjectID, "actor_user_id": &f.ActorUserID} {
		if s := q.Get(name); s != "" {
			id, err := uuid.Parse(s)
			if err != nil {
				return f, fmt.Sprintf("Invalid %s; expected a UUID.", name)
			}

			*dst = id
		}
	}

	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxPageSize {
			return f, fmt.Sprintf("Invalid limit; expected 1 to %d.", maxPageSize)
		}

		f.Limit = n
	}

	if s := q.Get("offset"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > math.MaxInt32 {
			return f, "Invalid offset; expected 0 or more."
		}

		f.Offset = n
	}

	return f, ""
}
