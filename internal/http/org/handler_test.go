package org_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/MrJamesThe3rd/finny/internal/auth"
	orgHandler "github.com/MrJamesThe3rd/finny/internal/http/org"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

// serve sends one request to the member routes as a member holding role.
func serve(t *testing.T, repo org.Repository, role org.Role, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	r := chi.NewRouter()
	h := orgHandler.NewHandler(org.NewService(repo))
	r.Route("/orgs", h.Routes)
	r.Route("/members", h.MemberRoutes)

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	ctx := auth.WithClaims(req.Context(), &auth.Claims{UserID: uuid.New()})
	ctx = org.WithMembership(ctx, &org.Membership{OrgID: uuid.New(), Role: role})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req.WithContext(ctx))

	return rec
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()

	var resp struct {
		Error struct{ Code string } `json:"error"`
	}

	_ = json.Unmarshal(rec.Body.Bytes(), &resp)

	return resp.Error.Code
}

func TestListOrgs_IncludesRoleAndPermissions(t *testing.T) {
	t.Parallel()

	repo := org.NewMockRepository(gomock.NewController(t))
	repo.EXPECT().ListForUser(gomock.Any(), gomock.Any()).Return([]*org.UserOrganization{
		{Organization: org.Organization{ID: uuid.New(), Name: "Books"}, Role: org.RoleViewer},
	}, nil)

	rec := serve(t, repo, "", http.MethodGet, "/orgs/", "")
	require.Equal(t, http.StatusOK, rec.Code)

	var got []struct {
		Role        string   `json:"role"`
		Permissions []string `json:"permissions"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got, 1)
	assert.Equal(t, "viewer", got[0].Role)
	assert.Contains(t, got[0].Permissions, "transactions:read")
	assert.NotContains(t, got[0].Permissions, "transactions:update")
}

// A manager manages everyone but owners. The new role is refused before the
// store is touched; the member's current role is refused by the store, under
// its lock, through the check the handler hands it.
func TestMemberWrites_CheckBothRoles(t *testing.T) {
	t.Parallel()

	target := uuid.New()

	tests := []struct {
		name     string
		method   string
		body     string
		setup    func(m *org.MockRepository)
		wantCode int
	}{
		{
			name:     "ManagerCannotAddAnOwner",
			method:   http.MethodPost,
			body:     `{"user_id":"` + target.String() + `","role":"owner"}`,
			wantCode: http.StatusForbidden,
		},
		{
			name:   "ManagerCanAddAViewer",
			method: http.MethodPost,
			body:   `{"user_id":"` + target.String() + `","role":"viewer"}`,
			setup: func(m *org.MockRepository) {
				m.EXPECT().AddMember(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantCode: http.StatusNoContent,
		},
		{
			name:     "ManagerCannotPromoteToOwner",
			method:   http.MethodPatch,
			body:     `{"role":"owner"}`,
			wantCode: http.StatusForbidden,
		},
		{
			name:   "ManagerCannotDemoteAnOwner",
			method: http.MethodPatch,
			body:   `{"role":"viewer"}`,
			setup: func(m *org.MockRepository) {
				m.EXPECT().ChangeRole(gomock.Any(), gomock.Any(), target, org.RoleViewer, gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ uuid.UUID, _ org.Role, may org.MayActOn) error {
						if !may(org.RoleOwner) {
							return org.ErrRoleForbidden
						}

						return nil
					})
			},
			wantCode: http.StatusForbidden,
		},
		{
			name:   "ManagerCannotRemoveAnOwner",
			method: http.MethodDelete,
			setup: func(m *org.MockRepository) {
				m.EXPECT().RevokeMember(gomock.Any(), gomock.Any(), target, gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ uuid.UUID, may org.MayActOn) error {
						if !may(org.RoleOwner) {
							return org.ErrRoleForbidden
						}

						return nil
					})
			},
			wantCode: http.StatusForbidden,
		},
		{
			name:   "ManagerCanRemoveAnAccountant",
			method: http.MethodDelete,
			setup: func(m *org.MockRepository) {
				m.EXPECT().RevokeMember(gomock.Any(), gomock.Any(), target, gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ uuid.UUID, may org.MayActOn) error {
						if !may(org.RoleAccountant) {
							return org.ErrRoleForbidden
						}

						return nil
					})
			},
			wantCode: http.StatusNoContent,
		},
		{
			name:   "LastOwnerIsAConflict",
			method: http.MethodPatch,
			body:   `{"role":"manager"}`,
			setup: func(m *org.MockRepository) {
				m.EXPECT().ChangeRole(gomock.Any(), gomock.Any(), target, org.RoleManager, gomock.Any()).
					Return(org.ErrLastOwner)
			},
			wantCode: http.StatusConflict,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			repo := org.NewMockRepository(gomock.NewController(t))
			if tt.setup != nil {
				tt.setup(repo)
			}

			path := "/members/"
			if tt.method != http.MethodPost {
				path += target.String()
			}

			rec := serve(t, repo, org.RoleManager, tt.method, path, tt.body)
			assert.Equal(t, tt.wantCode, rec.Code, rec.Body.String())

			if tt.wantCode == http.StatusForbidden {
				assert.Equal(t, "ROLE_FORBIDDEN", errCode(t, rec))
			}
		})
	}
}
