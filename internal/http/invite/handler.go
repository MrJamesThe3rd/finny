// Package invite serves invites: the organization's side (create, list,
// cancel) inside RequireOrg, and the invited person's side (look up, accept)
// on public, rate-limited routes.
package invite

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/authz"
	authHandler "github.com/MrJamesThe3rd/finny/internal/http/auth"
	finnyMiddleware "github.com/MrJamesThe3rd/finny/internal/http/middleware"
	"github.com/MrJamesThe3rd/finny/internal/httputil"
	"github.com/MrJamesThe3rd/finny/internal/invite"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

// TokenIssuer signs in a user who has just joined through an invite.
type TokenIssuer interface {
	IssueTokens(ctx context.Context, user *auth.User) (*auth.LoginResult, error)
}

type Handler struct {
	svc    *invite.Service
	tokens TokenIssuer
}

func NewHandler(svc *invite.Service, tokens TokenIssuer) *Handler {
	return &Handler{svc: svc, tokens: tokens}
}

// OrgRoutes registers the invites of the organization in X-Org-ID. Mount
// inside RequireOrg, behind members:read. Creating or cancelling an invite
// also needs members:<its role>.
func (h *Handler) OrgRoutes(r chi.Router) {
	r.With(finnyMiddleware.RequirePermission(authz.Perm("invites", "read"))).Get("/", h.list)
	r.Post("/", h.create)
	r.Delete("/{inviteID}", h.cancel)
}

// PublicRoutes registers the invited person's routes. They need no JWT, so
// mount them behind a rate limit. checkPassword is the login limiter, shared
// with /auth/login, and guards accepting with an existing account.
func (h *Handler) PublicRoutes(r chi.Router, checkPassword func(http.Handler) http.Handler) {
	r.Post("/lookup", h.lookup)
	r.With(checkPassword).Post("/accept", h.accept)
}

type inviteResponse struct {
	ID        uuid.UUID `json:"id"`
	Email     string    `json:"email"`
	Role      org.Role  `json:"role"`
	InvitedBy uuid.UUID `json:"invited_by"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

func toResponse(inv *invite.Invite) inviteResponse {
	return inviteResponse{
		ID: inv.ID, Email: inv.Email, Role: inv.Role, InvitedBy: inv.InvitedBy,
		CreatedAt: inv.CreatedAt, ExpiresAt: inv.ExpiresAt,
	}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	m, ok := membership(w, r)
	if !ok {
		return
	}

	invites, err := h.svc.List(r.Context(), m.OrgID)
	if err != nil {
		slog.Error("failed to list invites", "org_id", m.OrgID, "error", err)
		httputil.InternalError(w)

		return
	}

	resp := make([]inviteResponse, 0, len(invites))
	for _, inv := range invites {
		resp = append(resp, toResponse(inv))
	}

	httputil.WriteJSON(w, http.StatusOK, resp)
}

type createRequest struct {
	Email string   `json:"email" validate:"required,email"`
	Role  org.Role `json:"role"  validate:"required,oneof=owner manager accountant viewer"`
}

// createResponse carries the token once. The link is a path: the web app
// knows its own origin, and the token sits in the fragment so it never
// reaches a server log.
type createResponse struct {
	inviteResponse
	Token string `json:"token"`
	Path  string `json:"path"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req createRequest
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

	m, ok := membership(w, r)
	if !ok {
		return
	}

	inv, token, err := h.svc.Create(r.Context(), m.OrgID, req.Email, req.Role)
	if err != nil {
		if errors.Is(err, invite.ErrAlreadyMember) {
			httputil.WriteError(w, http.StatusConflict, "MEMBER_EXISTS",
				"This person is already a member of the organization.")

			return
		}

		slog.Error("failed to create invite", "org_id", m.OrgID, "error", err)
		httputil.InternalError(w)

		return
	}

	httputil.WriteJSON(w, http.StatusCreated, createResponse{
		inviteResponse: toResponse(inv),
		Token:          token,
		Path:           "/invite#" + token,
	})
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	inviteID, err := uuid.Parse(chi.URLParam(r, "inviteID"))
	if err != nil {
		httputil.BadRequest(w, "Invalid invite ID.")
		return
	}

	m, ok := membership(w, r)
	if !ok {
		return
	}

	may := func(role org.Role) bool { return authz.Can(m.Role, authz.MemberPerm(role)) }

	switch err := h.svc.Cancel(r.Context(), m.OrgID, inviteID, may); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, invite.ErrNotFound):
		httputil.NotFound(w)
	case errors.Is(err, org.ErrRoleForbidden):
		httputil.WriteError(w, http.StatusForbidden, "ROLE_FORBIDDEN",
			"Your role in this organization does not allow this.")
	default:
		slog.Error("failed to cancel invite", "org_id", m.OrgID, "error", err)
		httputil.InternalError(w)
	}
}

type lookupRequest struct {
	Token string `json:"token" validate:"required"`
}

type previewResponse struct {
	OrgName       string    `json:"org_name"`
	Email         string    `json:"email"`
	Role          org.Role  `json:"role"`
	ExpiresAt     time.Time `json:"expires_at"`
	AccountExists bool      `json:"account_exists"`
}

// lookup takes the token in the body, not the URL, so it stays out of logs.
func (h *Handler) lookup(w http.ResponseWriter, r *http.Request) {
	var req lookupRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}

	p, err := h.svc.Lookup(r.Context(), req.Token)
	if err != nil {
		writeInviteError(w, err)
		return
	}

	httputil.WriteJSON(w, http.StatusOK, previewResponse{
		OrgName: p.OrgName, Email: p.Email, Role: p.Role, ExpiresAt: p.ExpiresAt, AccountExists: p.AccountExists,
	})
}

// acceptRequest is one of two shapes. With login, an existing account signs
// in to accept; without it, a new account is made with username and name.
type acceptRequest struct {
	Token    string `json:"token"    validate:"required"`
	Password string `json:"password" validate:"required"`
	Login    string `json:"login"`
	Username string `json:"username" validate:"required_without=Login"`
	Name     string `json:"name"`
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    string `json:"expires_at"`
}

func (h *Handler) accept(w http.ResponseWriter, r *http.Request) {
	var req acceptRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.BadRequest(w, "Invalid request body.")
		return
	}

	if !httputil.Validate(w, req) {
		return
	}

	var (
		user *auth.User
		err  error
	)

	if req.Login != "" {
		user, err = h.svc.AcceptAsExisting(r.Context(), req.Token, req.Login, req.Password)
	} else {
		user, err = h.svc.AcceptAsNew(r.Context(), req.Token, invite.NewAccount{
			Username: req.Username, Name: req.Name, Password: req.Password,
		})
	}

	if err != nil {
		if errors.Is(err, auth.ErrUserExists) {
			httputil.WriteError(w, http.StatusConflict, "USERNAME_TAKEN",
				"That username is taken. Choose another.")

			return
		}

		if authHandler.WriteAccountError(w, err) {
			return
		}

		writeInviteError(w, err)

		return
	}

	result, err := h.tokens.IssueTokens(r.Context(), user)
	if err != nil {
		// The membership is granted; only signing in failed. Sending them to
		// the login page loses nothing.
		slog.Error("invite accepted but sign-in failed", "user_id", user.ID, "error", err)
		httputil.InternalError(w)

		return
	}

	httputil.WriteJSON(w, http.StatusOK, tokenResponse{
		AccessToken:  result.AccessToken,
		RefreshToken: result.RefreshToken,
		ExpiresAt:    result.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func writeInviteError(w http.ResponseWriter, err error) {
	if errors.Is(err, invite.ErrInvalid) {
		httputil.WriteError(w, http.StatusBadRequest, "INVITE_INVALID",
			"This invite link is not valid. It may have expired or already been used.")

		return
	}

	slog.Error("invite request failed", "error", err)
	httputil.InternalError(w)
}

func membership(w http.ResponseWriter, r *http.Request) (*org.Membership, bool) {
	m, err := org.CurrentMembership(r.Context())
	if err != nil {
		slog.Error("no organization in context", "path", r.URL.Path)
		httputil.InternalError(w)

		return nil, false
	}

	return m, true
}
