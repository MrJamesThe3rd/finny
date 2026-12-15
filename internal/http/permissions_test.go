package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/MrJamesThe3rd/finny/internal/auth"
	finnyHttp "github.com/MrJamesThe3rd/finny/internal/http"
	authHandler "github.com/MrJamesThe3rd/finny/internal/http/auth"
	documentHandler "github.com/MrJamesThe3rd/finny/internal/http/document"
	exportHandler "github.com/MrJamesThe3rd/finny/internal/http/export"
	importHandler "github.com/MrJamesThe3rd/finny/internal/http/importcsv"
	auditHandler "github.com/MrJamesThe3rd/finny/internal/http/instanceaudit"
	inviteHandler "github.com/MrJamesThe3rd/finny/internal/http/invite"
	matchingHandler "github.com/MrJamesThe3rd/finny/internal/http/matching"
	orgHandler "github.com/MrJamesThe3rd/finny/internal/http/org"
	txHandler "github.com/MrJamesThe3rd/finny/internal/http/transaction"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

// roleMemberships lets every request into its organization with one role.
type roleMemberships struct{ role org.Role }

func (m roleMemberships) GetMembership(_ context.Context, userID, orgID uuid.UUID) (*org.Membership, error) {
	return &org.Membership{UserID: userID, OrgID: orgID, Role: m.role}, nil
}

// isUnscoped names the routes outside RequireOrg on purpose: the CORS
// preflight, sign-in, accepting an invite, platform admin, and listing or
// creating your own organizations.
func isUnscoped(method, route string) bool {
	return method == http.MethodOptions ||
		strings.HasPrefix(route, "/api/v1/auth/") ||
		strings.HasPrefix(route, "/api/v1/invites/") ||
		strings.HasPrefix(route, "/api/v1/admin/") ||
		route == "/api/v1/orgs/"
}

// Every organization route must check a permission. A member whose role
// grants nothing is sent to each one; a route that lets them through is
// missing its RequirePermission. Handlers are nil, so reaching one panics,
// which the Recoverer turns into a 500 and the assertion catches.
func TestRouter_EveryOrgRouteChecksAPermission(t *testing.T) {
	t.Parallel()

	handler := finnyHttp.New(
		(*txHandler.Handler)(nil),
		(*importHandler.Handler)(nil),
		(*matchingHandler.Handler)(nil),
		(*exportHandler.Handler)(nil),
		(*documentHandler.Handler)(nil),
		(*authHandler.Handler)(nil),
		(*orgHandler.Handler)(nil),
		(*inviteHandler.Handler)(nil),
		(*auditHandler.Handler)(nil),
		roleMemberships{role: "no-permissions"},
		finnyHttp.Config{JWTSecret: testSecret, CORSAllowedOrigin: "http://localhost:5173"},
	)
	router, ok := handler.(chi.Routes)
	require.True(t, ok, "finnyHttp.New must return a chi router for this test to walk it")

	checked := 0

	err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if isUnscoped(method, route) {
			return nil
		}

		path := strings.NewReplacer("{id}", uuid.NewString(), "{userID}", uuid.NewString()).Replace(route)
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+bearerToken(t))
		req.Header.Set("X-Org-ID", uuid.NewString())
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", method, route)
		assert.Equal(t, "ROLE_FORBIDDEN", errCode(t, rec.Body.Bytes()), "%s %s", method, route)

		checked++

		return nil
	})
	require.NoError(t, err)
	assert.Greater(t, checked, 20, "the walk found too few routes to be the real tree")
}

// Every platform admin route must refuse a signed-in user who is not the
// instance admin. Handlers are nil, so one that is reached panics and the
// Recoverer's 500 fails the assertion.
func TestRouter_EveryAdminRouteRequiresAdmin(t *testing.T) {
	t.Parallel()

	handler := finnyHttp.New(
		(*txHandler.Handler)(nil),
		(*importHandler.Handler)(nil),
		(*matchingHandler.Handler)(nil),
		(*exportHandler.Handler)(nil),
		(*documentHandler.Handler)(nil),
		(*authHandler.Handler)(nil),
		(*orgHandler.Handler)(nil),
		(*inviteHandler.Handler)(nil),
		(*auditHandler.Handler)(nil),
		roleMemberships{role: org.RoleOwner},
		finnyHttp.Config{JWTSecret: testSecret, CORSAllowedOrigin: "http://localhost:5173"},
	)
	router, ok := handler.(chi.Routes)
	require.True(t, ok)

	token, err := auth.SignAccessToken(&auth.User{ID: uuid.New()}, testSecret, 15*time.Minute)
	require.NoError(t, err)

	var checked []string

	err = chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodOptions || !strings.HasPrefix(route, "/api/v1/admin/") {
			return nil
		}

		path := strings.NewReplacer("{userID}", uuid.NewString(), "{orgID}", uuid.NewString()).Replace(route)
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", method, route)
		assert.Equal(t, "FORBIDDEN", errCode(t, rec.Body.Bytes()), "%s %s", method, route)

		checked = append(checked, method+" "+route)

		return nil
	})
	require.NoError(t, err)
	assert.Contains(t, checked, "GET /api/v1/admin/audit/")
	assert.Len(t, checked, 6, "admin routes: %v", checked)
}
