package http_test

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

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

// ownerMemberships lets every request into its organization as owner.
type ownerMemberships struct{}

func (ownerMemberships) GetMembership(_ context.Context, userID, orgID uuid.UUID) (*org.Membership, error) {
	return &org.Membership{UserID: userID, OrgID: orgID, Role: org.RoleOwner}, nil
}

// routerWith builds the real route tree around a real auth handler whose
// repository knows no users, so every login is a 401 unless rate-limited.
func routerWith(t *testing.T, cfg finnyHttp.Config) http.Handler {
	t.Helper()

	repo := auth.NewMockRepository(gomock.NewController(t))
	repo.EXPECT().GetUserByLogin(gomock.Any(), gomock.Any()).Return(nil, auth.ErrUserNotFound).AnyTimes()
	svc := auth.NewService(repo, testSecret, 15*time.Minute, time.Hour)

	cfg.JWTSecret = testSecret
	cfg.CORSAllowedOrigin = "http://localhost:5173"

	return finnyHttp.New(
		(*txHandler.Handler)(nil),
		(*importHandler.Handler)(nil),
		(*matchingHandler.Handler)(nil),
		(*exportHandler.Handler)(nil),
		(*documentHandler.Handler)(nil),
		authHandler.NewHandler(svc),
		(*orgHandler.Handler)(nil),
		(*inviteHandler.Handler)(nil),
		(*auditHandler.Handler)(nil),
		ownerMemberships{},
		cfg,
	)
}

func login(t *testing.T, router http.Handler, remoteAddr, name string, header ...string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"login":"`+name+`","password":"wrong-password"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remoteAddr

	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	return rec
}

func TestRouter_SecurityHeaders(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	newTestRouter(t).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/transactions", nil))

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "no-referrer", rec.Header().Get("Referrer-Policy"))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
}

func TestRouter_RejectsOversizedJSONBody(t *testing.T) {
	t.Parallel()

	body := `{"login":"` + strings.Repeat("a", 1<<20) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	newTestRouter(t).ServeHTTP(rec, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.Equal(t, "BODY_TOO_LARGE", errCode(t, rec.Body.Bytes()))
}

// Document uploads are multipart. They used to sit inside the JSON-only
// transactions group, which answered every upload with 415.
func TestRouter_DocumentUploadAcceptsMultipart(t *testing.T) {
	t.Parallel()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "invoice.pdf")
	require.NoError(t, err)
	_, _ = part.Write([]byte("%PDF-1.4"))
	require.NoError(t, mw.Close())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/transactions/"+uuid.NewString()+"/document", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+bearerToken(t))
	req.Header.Set("X-Org-ID", uuid.NewString())

	rec := httptest.NewRecorder()
	// The document handler is nil, so a request that gets past the guards
	// panics into Recoverer's 500. What matters is that no guard refused it.
	routerWith(t, finnyHttp.Config{}).ServeHTTP(rec, req)

	assert.NotEqual(t, http.StatusUnsupportedMediaType, rec.Code)
	assert.NotEqual(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestRouter_LoginRateLimits(t *testing.T) {
	t.Parallel()

	router := routerWith(t, finnyHttp.Config{RateLimit: finnyHttp.RateLimit{
		PerIP: 3, PerIPWindow: time.Minute,
		PerLogin: 2, PerLoginWindow: time.Minute,
	}})

	const client, other = "192.0.2.1:4000", "198.51.100.7:4000"

	assert.Equal(t, http.StatusUnauthorized, login(t, router, client, "alice").Code)
	assert.Equal(t, http.StatusUnauthorized, login(t, router, client, "ALICE").Code)

	// The third try on one name is refused, whatever its case.
	limited := login(t, router, client, "Alice")
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.Equal(t, "RATE_LIMITED", errCode(t, limited.Body.Bytes()))
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))

	// The fourth request from the address is refused, whatever the name.
	assert.Equal(t, http.StatusTooManyRequests, login(t, router, client, "bob").Code)

	// Another address is unaffected, and bob's refused try did not count.
	assert.Equal(t, http.StatusUnauthorized, login(t, router, other, "bob").Code)
}

// Behind a reverse proxy every connection comes from the proxy, so the client
// address must come from X-Forwarded-For, but only when the proxy sent it.
func TestRouter_RateLimitReadsClientIPFromTrustedProxyOnly(t *testing.T) {
	t.Parallel()

	router := routerWith(t, finnyHttp.Config{
		TrustedProxies: []string{"10.0.0.0/8"},
		RateLimit:      finnyHttp.RateLimit{PerIP: 1, PerIPWindow: time.Minute, PerLogin: 100, PerLoginWindow: time.Minute},
	})

	const proxy = "10.0.0.5:4000"

	assert.Equal(t, http.StatusUnauthorized, login(t, router, proxy, "a", "X-Forwarded-For", "203.0.113.1").Code)
	assert.Equal(t, http.StatusUnauthorized, login(t, router, proxy, "b", "X-Forwarded-For", "203.0.113.2").Code,
		"two clients behind the proxy have their own limits")
	assert.Equal(t, http.StatusTooManyRequests, login(t, router, proxy, "c", "X-Forwarded-For", "203.0.113.1").Code)

	// A client connecting directly cannot claim another address.
	const direct = "192.0.2.9:4000"

	assert.Equal(t, http.StatusUnauthorized, login(t, router, direct, "d", "X-Forwarded-For", "203.0.113.50").Code)
	assert.Equal(t, http.StatusTooManyRequests, login(t, router, direct, "e", "X-Forwarded-For", "203.0.113.51").Code)
}
