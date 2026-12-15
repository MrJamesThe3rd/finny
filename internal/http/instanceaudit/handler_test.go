package instanceaudit_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditHandler "github.com/MrJamesThe3rd/finny/internal/http/instanceaudit"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit"
)

// fakeLog records the filter it was asked for and answers with page.
type fakeLog struct {
	got  *instanceaudit.Filter
	page instanceaudit.Page
	err  error
}

func (f *fakeLog) List(_ context.Context, filter instanceaudit.Filter) (instanceaudit.Page, error) {
	f.got = &filter
	return f.page, f.err
}

func serve(t *testing.T, log *fakeLog, query string) *httptest.ResponseRecorder {
	t.Helper()

	r := chi.NewRouter()
	auditHandler.NewHandler(log).Routes(r)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+query, nil))

	return rec
}

func TestList_Filter(t *testing.T) {
	t.Parallel()

	subject, actor := uuid.New(), uuid.New()

	tests := []struct {
		name  string
		query string
		want  instanceaudit.Filter
	}{
		{name: "Defaults", query: "", want: instanceaudit.Filter{Limit: 50}},
		{
			name:  "Everything",
			query: "?subject_type=user&subject_id=" + subject.String() + "&actor_user_id=" + actor.String() + "&limit=10&offset=20",
			want: instanceaudit.Filter{
				SubjectType: "user", SubjectID: subject, ActorUserID: actor, Limit: 10, Offset: 20,
			},
		},
		{name: "Organization", query: "?subject_type=organization", want: instanceaudit.Filter{SubjectType: "organization", Limit: 50}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			log := &fakeLog{}
			rec := serve(t, log, tt.query)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, tt.want, *log.got)
		})
	}
}

func TestList_BadQuery(t *testing.T) {
	t.Parallel()

	for _, query := range []string{
		"?subject_type=transaction",
		"?subject_id=nope",
		"?actor_user_id=nope",
		"?limit=0",
		"?limit=201",
		"?limit=x",
		"?offset=-1",
		"?offset=99999999999",
	} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()

			log := &fakeLog{}
			rec := serve(t, log, query)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Nil(t, log.got, "the log was read despite a bad query")
		})
	}
}

func TestList_Response(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.FixedZone("x", 3600))
	kept, gone := uuid.New(), uuid.New()
	log := &fakeLog{page: instanceaudit.Page{
		Total: 7,
		Entries: []instanceaudit.Logged{
			{
				ID: uuid.New(), ActorUserID: kept, ActorUsername: "admin", Action: instanceaudit.ActionCreateUser,
				SubjectType: "user", SubjectID: uuid.New(), Detail: json.RawMessage(`{"email":"a@b.c"}`), At: at,
			},
			{
				ID: uuid.New(), ActorUserID: gone, Action: instanceaudit.ActionRestoreOrg,
				SubjectType: "organization", SubjectID: uuid.New(), At: at,
			},
		},
	}}

	rec := serve(t, log, "")
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Total int              `json:"total"`
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	assert.Equal(t, 7, body.Total)
	require.Len(t, body.Items, 2)
	assert.Equal(t, "admin", body.Items[0]["actor_username"])
	assert.Equal(t, map[string]any{"email": "a@b.c"}, body.Items[0]["detail"])
	assert.Equal(t, "2026-12-15T09:00:00Z", body.Items[0]["at"])

	// A deleted actor keeps their id; the name and an absent detail are null.
	assert.Equal(t, gone.String(), body.Items[1]["actor_user_id"])
	assert.Contains(t, body.Items[1], "actor_username")
	assert.Nil(t, body.Items[1]["actor_username"])
	assert.Contains(t, body.Items[1], "detail")
	assert.Nil(t, body.Items[1]["detail"])
}

func TestList_EmptyIsAnArray(t *testing.T) {
	t.Parallel()

	rec := serve(t, &fakeLog{}, "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"items":[],"total":0}`, rec.Body.String())
}

func TestList_StoreError(t *testing.T) {
	t.Parallel()

	rec := serve(t, &fakeLog{err: errors.New("boom")}, "")

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "boom")
}
