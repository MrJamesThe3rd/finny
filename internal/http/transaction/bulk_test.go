package transaction_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	txHandler "github.com/MrJamesThe3rd/finny/internal/http/transaction"
	"github.com/MrJamesThe3rd/finny/internal/org"
	"github.com/MrJamesThe3rd/finny/internal/transaction"
)

// serveBulk sends method path with body as role to a handler over repo. The
// mock fails the test on any call it was not told to expect, so a case that
// sets no expectation also proves the store was never reached.
func serveBulk(t *testing.T, repo *transaction.MockRepository, role org.Role, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	r := chi.NewRouter()
	txHandler.NewHandler(transaction.NewService(repo)).Routes(r)

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = req.WithContext(org.WithMembership(req.Context(), &org.Membership{
		ID: uuid.New(), UserID: uuid.New(), OrgID: uuid.New(), Role: role,
	}))

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	return rec
}

func newIDs(n int) []uuid.UUID {
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = uuid.New()
	}

	return ids
}

func idsJSON(ids []uuid.UUID) string {
	b, _ := json.Marshal(ids)
	return string(b)
}

type errorBody struct {
	Error struct {
		Code string      `json:"code"`
		IDs  []uuid.UUID `json:"ids"`
	} `json:"error"`
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) errorBody {
	t.Helper()

	var body errorBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())

	return body
}

// The bulk status endpoint applies exactly the single endpoint's permission:
// the one to set the target status.
func TestUpdateStatuses_Permission(t *testing.T) {
	t.Parallel()

	tests := []struct {
		role   org.Role
		status transaction.Status
		want   int
	}{
		{org.RoleViewer, transaction.StatusComplete, http.StatusForbidden},
		{org.RoleAccountant, transaction.StatusComplete, http.StatusNoContent},
		{org.RoleAccountant, transaction.StatusPendingInvoice, http.StatusNoContent},
		{org.RoleAccountant, transaction.StatusDraft, http.StatusForbidden},
		{org.RoleAccountant, transaction.StatusNoInvoice, http.StatusForbidden},
		{org.RoleManager, transaction.StatusDraft, http.StatusNoContent},
		{org.RoleManager, transaction.StatusNoInvoice, http.StatusNoContent},
		{org.RoleOwner, transaction.StatusDraft, http.StatusNoContent},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/%s", tt.role, tt.status), func(t *testing.T) {
			t.Parallel()

			ids := newIDs(2)
			repo := transaction.NewMockRepository(gomock.NewController(t))
			if tt.want == http.StatusNoContent {
				repo.EXPECT().UpdateStatuses(gomock.Any(), ids, tt.status).Return(nil)
			}

			body := fmt.Sprintf(`{"ids":%s,"status":%q}`, idsJSON(ids), tt.status)
			rec := serveBulk(t, repo, tt.role, http.MethodPatch, "/status", body)

			require.Equal(t, tt.want, rec.Code, rec.Body.String())
			if tt.want == http.StatusForbidden {
				assert.Equal(t, "ROLE_FORBIDDEN", decodeError(t, rec).Error.Code)
			}
		})
	}
}

func TestDeleteMany_Permission(t *testing.T) {
	t.Parallel()

	tests := []struct {
		role org.Role
		want int
	}{
		{org.RoleViewer, http.StatusForbidden},
		{org.RoleAccountant, http.StatusForbidden},
		{org.RoleManager, http.StatusNoContent},
		{org.RoleOwner, http.StatusNoContent},
	}

	for _, tt := range tests {
		t.Run(string(tt.role), func(t *testing.T) {
			t.Parallel()

			ids := newIDs(2)
			repo := transaction.NewMockRepository(gomock.NewController(t))
			if tt.want == http.StatusNoContent {
				repo.EXPECT().DeleteTransactions(gomock.Any(), ids).Return(nil)
			}

			rec := serveBulk(t, repo, tt.role, http.MethodPost, "/delete", `{"ids":`+idsJSON(ids)+`}`)

			require.Equal(t, tt.want, rec.Code, rec.Body.String())
		})
	}
}

// Both endpoints take 1 to 500 well-formed ids, and refuse anything else
// before touching the store.
func TestBulk_IDLimits(t *testing.T) {
	t.Parallel()

	endpoints := []struct {
		name   string
		method string
		path   string
		body   func(ids string) string
		expect func(repo *transaction.MockRepository)
	}{
		{
			name:   "Status",
			method: http.MethodPatch,
			path:   "/status",
			body:   func(ids string) string { return `{"ids":` + ids + `,"status":"complete"}` },
			expect: func(repo *transaction.MockRepository) {
				repo.EXPECT().UpdateStatuses(gomock.Any(), gomock.Any(), transaction.StatusComplete).Return(nil)
			},
		},
		{
			name:   "Delete",
			method: http.MethodPost,
			path:   "/delete",
			body:   func(ids string) string { return `{"ids":` + ids + `}` },
			expect: func(repo *transaction.MockRepository) {
				repo.EXPECT().DeleteTransactions(gomock.Any(), gomock.Any()).Return(nil)
			},
		},
	}

	cases := []struct {
		name string
		ids  string
		want int
	}{
		{"One", idsJSON(newIDs(1)), http.StatusNoContent},
		{"FiveHundred", idsJSON(newIDs(transaction.MaxBulkIDs)), http.StatusNoContent},
		{"None", `[]`, http.StatusBadRequest},
		{"Missing", `null`, http.StatusBadRequest},
		{"FiveHundredOne", idsJSON(newIDs(transaction.MaxBulkIDs + 1)), http.StatusBadRequest},
		{"NotAUUID", `["not-a-uuid"]`, http.StatusBadRequest},
	}

	for _, ep := range endpoints {
		for _, tc := range cases {
			t.Run(ep.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				repo := transaction.NewMockRepository(gomock.NewController(t))
				if tc.want == http.StatusNoContent {
					ep.expect(repo)
				}

				rec := serveBulk(t, repo, org.RoleOwner, ep.method, ep.path, ep.body(tc.ids))

				require.Equal(t, tc.want, rec.Code, rec.Body.String())
			})
		}
	}
}

// A repeated id counts once, so the store sees each transaction once and
// writes one audit entry for it.
func TestBulk_DuplicateIDsCollapse(t *testing.T) {
	t.Parallel()

	a, b := uuid.New(), uuid.New()
	sent := idsJSON([]uuid.UUID{a, b, a, b, a})
	want := []uuid.UUID{a, b}

	t.Run("Status", func(t *testing.T) {
		t.Parallel()

		repo := transaction.NewMockRepository(gomock.NewController(t))
		repo.EXPECT().UpdateStatuses(gomock.Any(), want, transaction.StatusComplete).Return(nil)

		rec := serveBulk(t, repo, org.RoleOwner, http.MethodPatch, "/status", `{"ids":`+sent+`,"status":"complete"}`)
		require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	})

	t.Run("Delete", func(t *testing.T) {
		t.Parallel()

		repo := transaction.NewMockRepository(gomock.NewController(t))
		repo.EXPECT().DeleteTransactions(gomock.Any(), want).Return(nil)

		rec := serveBulk(t, repo, org.RoleOwner, http.MethodPost, "/delete", `{"ids":`+sent+`}`)
		require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	})
}

// A missing id is a 404 that names it, with the code the client keys on.
func TestBulk_NotFoundNamesTheIDs(t *testing.T) {
	t.Parallel()

	ids := newIDs(3)
	missing := []uuid.UUID{ids[1]}

	t.Run("Status", func(t *testing.T) {
		t.Parallel()

		repo := transaction.NewMockRepository(gomock.NewController(t))
		repo.EXPECT().UpdateStatuses(gomock.Any(), ids, transaction.StatusComplete).
			Return(&transaction.NotFoundError{IDs: missing})

		rec := serveBulk(t, repo, org.RoleOwner, http.MethodPatch, "/status", `{"ids":`+idsJSON(ids)+`,"status":"complete"}`)

		require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
		body := decodeError(t, rec)
		assert.Equal(t, "TRANSACTIONS_NOT_FOUND", body.Error.Code)
		assert.Equal(t, missing, body.Error.IDs)
	})

	t.Run("Delete", func(t *testing.T) {
		t.Parallel()

		repo := transaction.NewMockRepository(gomock.NewController(t))
		repo.EXPECT().DeleteTransactions(gomock.Any(), ids).Return(&transaction.NotFoundError{IDs: missing})

		rec := serveBulk(t, repo, org.RoleOwner, http.MethodPost, "/delete", `{"ids":`+idsJSON(ids)+`}`)

		require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
		body := decodeError(t, rec)
		assert.Equal(t, "TRANSACTIONS_NOT_FOUND", body.Error.Code)
		assert.Equal(t, missing, body.Error.IDs)
	})
}

// The bulk path must not open the policy the single path closes: a bad
// status is refused before any permission or store work.
func TestUpdateStatuses_RejectsUnknownStatus(t *testing.T) {
	t.Parallel()

	repo := transaction.NewMockRepository(gomock.NewController(t))
	rec := serveBulk(t, repo, org.RoleOwner, http.MethodPatch, "/status", `{"ids":`+idsJSON(newIDs(1))+`,"status":"archived"}`)

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}
