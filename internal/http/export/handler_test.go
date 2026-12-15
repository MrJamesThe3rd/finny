package export_test

import (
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

	"github.com/MrJamesThe3rd/finny/internal/document"
	"github.com/MrJamesThe3rd/finny/internal/export"
	exportHandler "github.com/MrJamesThe3rd/finny/internal/http/export"
	"github.com/MrJamesThe3rd/finny/internal/transaction"
)

// serve posts body to path on an export handler over repo. The transactions
// it lists carry no documents, so no document backend is needed.
func serve(t *testing.T, repo *transaction.MockRepository, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	svc := export.NewService(transaction.NewService(repo), document.NewService(nil, document.NewRegistry()))

	r := chi.NewRouter()
	exportHandler.NewHandler(svc).Routes(r)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))

	return rec
}

func idsJSON(ids ...uuid.UUID) string {
	b, _ := json.Marshal(ids)
	return string(b)
}

var paths = []string{"/", "/download"}

// ids replace the date range; sending both, or an empty or oversized list, is
// refused before anything is listed.
func TestExport_RejectsMalformedIDs(t *testing.T) {
	t.Parallel()

	tooMany := make([]uuid.UUID, transaction.MaxBulkIDs+1)
	for i := range tooMany {
		tooMany[i] = uuid.New()
	}

	bodies := map[string]string{
		"IDsAndStartDate": `{"ids":` + idsJSON(uuid.New()) + `,"start_date":"2026-01-01T00:00:00Z"}`,
		"IDsAndEndDate":   `{"ids":` + idsJSON(uuid.New()) + `,"end_date":"2026-01-31T00:00:00Z"}`,
		"EmptyIDs":        `{"ids":[]}`,
		"TooManyIDs":      `{"ids":` + idsJSON(tooMany...) + `}`,
		"NotAUUID":        `{"ids":["nope"]}`,
	}

	for _, path := range paths {
		for name, body := range bodies {
			t.Run(path+"/"+name, func(t *testing.T) {
				t.Parallel()

				repo := transaction.NewMockRepository(gomock.NewController(t))
				rec := serve(t, repo, path, body)

				assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			})
		}
	}
}

// A missing id is the same 404 the bulk transaction endpoints give.
func TestExport_MissingIDIsNotFound(t *testing.T) {
	t.Parallel()

	present, missing := uuid.New(), uuid.New()

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			repo := transaction.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().ListTransactions(gomock.Any(), transaction.ListFilter{IDs: []uuid.UUID{present, missing}}).
				Return([]*transaction.Transaction{{ID: present}}, nil)

			rec := serve(t, repo, path, `{"ids":`+idsJSON(present, missing, present)+`}`)

			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

			var body struct {
				Error struct {
					Code string      `json:"code"`
					IDs  []uuid.UUID `json:"ids"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, "TRANSACTIONS_NOT_FOUND", body.Error.Code)
			assert.Equal(t, []uuid.UUID{missing}, body.Error.IDs)
		})
	}
}

func TestExport_ByIDs(t *testing.T) {
	t.Parallel()

	a, b := uuid.New(), uuid.New()

	repo := transaction.NewMockRepository(gomock.NewController(t))
	repo.EXPECT().ListTransactions(gomock.Any(), transaction.ListFilter{IDs: []uuid.UUID{a, b}}).
		Return([]*transaction.Transaction{{ID: a}, {ID: b}}, nil)

	rec := serve(t, repo, "/", `{"ids":`+idsJSON(a, b)+`}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Transactions []struct {
			ID uuid.UUID `json:"id"`
		} `json:"transactions"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Transactions, 2)
}

// Without ids the export is what it was: a date range, either end optional,
// and none at all for the whole history.
func TestExport_WithoutIDsIsUnchanged(t *testing.T) {
	t.Parallel()

	bodies := []string{`{}`, `{"start_date":"2026-01-01T00:00:00Z"}`, `{"start_date":"2026-01-01T00:00:00Z","end_date":"2026-01-31T00:00:00Z"}`}

	for _, body := range bodies {
		t.Run(body, func(t *testing.T) {
			t.Parallel()

			repo := transaction.NewMockRepository(gomock.NewController(t))
			repo.EXPECT().ListTransactions(gomock.Any(), gomock.Cond(func(f transaction.ListFilter) bool {
				return f.IDs == nil
			})).Return(nil, nil)

			rec := serve(t, repo, "/", body)

			assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		})
	}
}
