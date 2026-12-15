package org

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/authz"
	finnyMiddleware "github.com/MrJamesThe3rd/finny/internal/http/middleware"
	"github.com/MrJamesThe3rd/finny/internal/httputil"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

// Handler serves /orgs. The list and create routes sit outside RequireOrg —
// a user with no organization yet must be able to reach them — while the
// member routes are header-addressed and sit inside RequireOrg, behind
// members:read. Acting on a member also needs members:<their role>.
type Handler struct {
	svc *org.Service
}

func NewHandler(svc *org.Service) *Handler {
	return &Handler{svc: svc}
}

// Routes registers the routes reachable with only a JWT.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/", h.list)
	r.Post("/", h.create)
}

// CurrentRoutes registers the settings of the organization in X-Org-ID.
// Must be mounted inside RequireOrg.
func (h *Handler) CurrentRoutes(r chi.Router) {
	r.With(finnyMiddleware.RequirePermission(authz.Perm("org", "rename"))).Patch("/", h.update)
	r.With(finnyMiddleware.RequirePermission(authz.Perm("org", "delete"))).Delete("/", h.delete)
}

// AdminRoutes registers the instance admin's organization routes. Must be
// mounted behind RequireAdmin; they reach every organization, deleted ones
// included.
func (h *Handler) AdminRoutes(r chi.Router) {
	r.Get("/deleted", h.listDeleted)
	r.Post("/{orgID}/restore", h.restore)
}

// MemberRoutes registers the member routes. The router puts members:read in
// front of them; each write checks the roles it touches.
func (h *Handler) MemberRoutes(r chi.Router) {
	r.Get("/", h.listMembers)
	r.Post("/", h.addMember)
	r.Patch("/{userID}", h.changeRole)
	r.Delete("/{userID}", h.revokeMember)
}

// orgResponse carries the caller's role and everything it lets them do, so
// the UI can hide what the server would refuse.
type orgResponse struct {
	ID          uuid.UUID          `json:"id"`
	Name        string             `json:"name"`
	NIF         string             `json:"nif,omitempty"`
	CreatedAt   time.Time          `json:"created_at"`
	Role        org.Role           `json:"role"`
	Permissions []authz.Permission `json:"permissions"`
}

func toResponse(o *org.Organization, role org.Role) orgResponse {
	return orgResponse{
		ID:          o.ID,
		Name:        o.Name,
		NIF:         o.NIF,
		CreatedAt:   o.CreatedAt,
		Role:        role,
		Permissions: authz.Permissions(role),
	}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	orgs, err := h.svc.ListForUser(r.Context(), auth.UserID(r.Context()))
	if err != nil {
		slog.Error("failed to list organizations", "error", err)
		httputil.InternalError(w)

		return
	}

	resp := make([]orgResponse, 0, len(orgs))
	for _, o := range orgs {
		resp = append(resp, toResponse(&o.Organization, o.Role))
	}

	httputil.WriteJSON(w, http.StatusOK, resp)
}

type updateOrgRequest struct {
	Name *string `json:"name" validate:"omitempty,min=1"`
	NIF  *string `json:"nif"`
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	var req updateOrgRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}

	if !httputil.Validate(w, req) {
		return
	}

	if req.Name != nil && *req.Name == "" {
		httputil.BadRequest(w, "Name cannot be empty.")
		return
	}

	m, err := org.CurrentMembership(r.Context())
	if err != nil {
		slog.Error("no organization in context", "path", r.URL.Path)
		httputil.InternalError(w)

		return
	}

	o, err := h.svc.Update(r.Context(), m.OrgID, org.UpdateOrgParams{Name: req.Name, NIF: req.NIF})
	if err != nil {
		switch {
		case errors.Is(err, org.ErrInvalidNIF):
			httputil.BadRequest(w, "Invalid NIF.")
		case errors.Is(err, org.ErrNotFound):
			httputil.NotFound(w)
		default:
			slog.Error("failed to update organization", "org_id", m.OrgID, "error", err)
			httputil.InternalError(w)
		}

		return
	}

	httputil.WriteJSON(w, http.StatusOK, toResponse(o, m.Role))
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	orgID, ok := currentOrgID(w, r)
	if !ok {
		return
	}

	if err := h.svc.Delete(r.Context(), orgID); err != nil {
		if errors.Is(err, org.ErrNotFound) {
			httputil.NotFound(w)
			return
		}

		slog.Error("failed to delete organization", "org_id", orgID, "error", err)
		httputil.InternalError(w)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type deletedOrgResponse struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	NIF       string    `json:"nif,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	DeletedAt time.Time `json:"deleted_at"`
}

func (h *Handler) listDeleted(w http.ResponseWriter, r *http.Request) {
	orgs, err := h.svc.ListDeleted(r.Context())
	if err != nil {
		slog.Error("failed to list deleted organizations", "error", err)
		httputil.InternalError(w)

		return
	}

	resp := make([]deletedOrgResponse, 0, len(orgs))
	for _, o := range orgs {
		resp = append(resp, deletedOrgResponse{
			ID: o.ID, Name: o.Name, NIF: o.NIF, CreatedAt: o.CreatedAt, DeletedAt: *o.DeletedAt,
		})
	}

	httputil.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) restore(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgID"))
	if err != nil {
		httputil.BadRequest(w, "Invalid organization ID.")
		return
	}

	if err := h.svc.Restore(r.Context(), orgID); err != nil {
		switch {
		case errors.Is(err, org.ErrNotFound):
			httputil.NotFound(w)
		case errors.Is(err, org.ErrNotDeleted):
			httputil.WriteError(w, http.StatusConflict, "ORG_NOT_DELETED",
				"This organization is not deleted.")
		default:
			slog.Error("failed to restore organization", "org_id", orgID, "error", err)
			httputil.InternalError(w)
		}

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type createOrgRequest struct {
	Name string `json:"name" validate:"required"`
	NIF  string `json:"nif"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req createOrgRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}

	if !httputil.Validate(w, req) {
		return
	}

	o, err := h.svc.Create(r.Context(), auth.UserID(r.Context()), org.CreateOrgParams{
		Name: req.Name,
		NIF:  req.NIF,
	})
	if err != nil {
		if errors.Is(err, org.ErrInvalidNIF) {
			httputil.BadRequest(w, "Invalid NIF.")
			return
		}

		slog.Error("failed to create organization", "error", err)
		httputil.InternalError(w)

		return
	}

	httputil.WriteJSON(w, http.StatusCreated, toResponse(o, org.RoleOwner))
}

type memberResponse struct {
	UserID   uuid.UUID `json:"user_id"`
	Email    string    `json:"email"`
	Name     string    `json:"name"`
	Username string    `json:"username,omitempty"`
	Role     org.Role  `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

func (h *Handler) listMembers(w http.ResponseWriter, r *http.Request) {
	orgID, ok := currentOrgID(w, r)
	if !ok {
		return
	}

	members, err := h.svc.ListMembers(r.Context(), orgID)
	if err != nil {
		slog.Error("failed to list members", "org_id", orgID, "error", err)
		httputil.InternalError(w)

		return
	}

	resp := make([]memberResponse, 0, len(members))
	for _, m := range members {
		resp = append(resp, memberResponse{
			UserID:   m.UserID,
			Email:    m.Email,
			Name:     m.Name,
			Username: m.Username,
			Role:     m.Role,
			JoinedAt: m.JoinedAt,
		})
	}

	httputil.WriteJSON(w, http.StatusOK, resp)
}

type addMemberRequest struct {
	UserID uuid.UUID `json:"user_id" validate:"required"`
	Role   org.Role  `json:"role"    validate:"required,oneof=owner manager accountant viewer"`
}

func (h *Handler) addMember(w http.ResponseWriter, r *http.Request) {
	var req addMemberRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}

	if !httputil.Validate(w, req) {
		return
	}

	if !finnyMiddleware.Authorize(w, r, authz.MemberPerm(req.Role)) {
		return
	}

	orgID, ok := currentOrgID(w, r)
	if !ok {
		return
	}

	if err := h.svc.AddMember(r.Context(), orgID, req.UserID, req.Role); err != nil {
		if errors.Is(err, org.ErrInvalidRole) {
			httputil.BadRequest(w, "Invalid role.")
			return
		}

		if errors.Is(err, org.ErrMemberExists) {
			httputil.WriteError(w, http.StatusConflict, "MEMBER_EXISTS",
				"This user is already a member of the organization.")

			return
		}

		slog.Error("failed to add member", "org_id", orgID, "error", err)
		httputil.InternalError(w)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type changeRoleRequest struct {
	Role org.Role `json:"role" validate:"required,oneof=owner manager accountant viewer"`
}

func (h *Handler) changeRole(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(chi.URLParam(r, "userID"))
	if err != nil {
		httputil.BadRequest(w, "Invalid user ID.")
		return
	}

	var req changeRoleRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}

	if !httputil.Validate(w, req) {
		return
	}

	orgID, ok := currentOrgID(w, r)
	if !ok {
		return
	}

	err = h.svc.ChangeRole(r.Context(), orgID, userID, req.Role, mayActOn(r))
	if !writeMemberError(w, err, orgID, "change role") {
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) revokeMember(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(chi.URLParam(r, "userID"))
	if err != nil {
		httputil.BadRequest(w, "Invalid user ID.")
		return
	}

	orgID, ok := currentOrgID(w, r)
	if !ok {
		return
	}

	err = h.svc.RevokeMember(r.Context(), orgID, userID, mayActOn(r))
	if !writeMemberError(w, err, orgID, "revoke member") {
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// mayActOn asks the policy whether the caller's role may act on a member who
// holds role. RequireOrg has already put the caller's membership in context.
func mayActOn(r *http.Request) org.MayActOn {
	return func(role org.Role) bool {
		m, err := org.CurrentMembership(r.Context())
		return err == nil && authz.Can(m.Role, authz.MemberPerm(role))
	}
}

// writeMemberError answers for an error from a member write and reports
// whether the handler may go on, which is only when err is nil.
func writeMemberError(w http.ResponseWriter, err error, orgID uuid.UUID, action string) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, org.ErrInvalidRole):
		httputil.BadRequest(w, "Invalid role.")
	case errors.Is(err, org.ErrNotFound):
		httputil.NotFound(w)
	case errors.Is(err, org.ErrRoleForbidden):
		httputil.WriteError(w, http.StatusForbidden, "ROLE_FORBIDDEN",
			"Your role in this organization does not allow this.")
	case errors.Is(err, org.ErrLastOwner):
		httputil.WriteError(w, http.StatusConflict, "LAST_OWNER",
			"An organization must keep at least one owner.")
	default:
		slog.Error("member write failed", "action", action, "org_id", orgID, "error", err)
		httputil.InternalError(w)
	}

	return false
}

// currentOrgID reads the organization RequireOrg resolved. Its absence is a
// routing bug, answered with a 500.
func currentOrgID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	orgID, err := org.OrgID(r.Context())
	if err != nil {
		slog.Error("no organization in context", "path", r.URL.Path)
		httputil.InternalError(w)

		return uuid.Nil, false
	}

	return orgID, true
}
