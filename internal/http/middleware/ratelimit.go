package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/httprate"

	"github.com/MrJamesThe3rd/finny/internal/httputil"
)

// ClientIP records the client's address for the rate limiters. With no
// trusted proxies it is the TCP peer. Behind a reverse proxy every peer is the
// proxy, so the address is read from X-Forwarded-For instead, and only when
// the peer is one of trustedProxies (CIDRs): a client that reaches the server
// directly cannot claim another address.
func ClientIP(trustedProxies []string) func(http.Handler) http.Handler {
	if len(trustedProxies) == 0 {
		return chimw.ClientIPFromRemoteAddr
	}

	return chimw.ClientIPFromXFF(trustedProxies...)
}

// LimitByIP allows limit requests per window from one client address. It
// needs ClientIP upstream; without it every client would share one bucket.
func LimitByIP(limit int, window time.Duration) func(http.Handler) http.Handler {
	return httprate.LimitBy(limit, window, func(r *http.Request) (string, error) {
		ip := chimw.GetClientIP(r.Context())
		if ip == "" {
			ip = "unknown"
		}

		return "ip:" + httprate.CanonicalizeIP(ip), nil
	}, httprate.WithLimitHandler(tooManyRequests))
}

// LimitByLogin allows limit login attempts per window against one login name,
// from any address, so guessing one account's password from many addresses is
// throttled too. Names are compared case-insensitively, as login compares them.
// The body is read here and put back for the handler; the body size limit
// upstream bounds the read.
func LimitByLogin(limit int, window time.Duration) func(http.Handler) http.Handler {
	return httprate.LimitBy(limit, window, func(r *http.Request) (string, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return "", err
		}

		r.Body = io.NopCloser(bytes.NewReader(body))

		var req struct {
			Login string `json:"login"`
		}
		// A body that does not parse shares one bucket; the handler rejects it.
		_ = json.Unmarshal(body, &req)

		return "login:" + strings.ToLower(strings.TrimSpace(req.Login)), nil
	},
		httprate.WithLimitHandler(tooManyRequests),
		httprate.WithErrorHandler(func(w http.ResponseWriter, _ *http.Request, _ error) {
			httputil.BadRequest(w, "Invalid request body.")
		}),
	)
}

func tooManyRequests(w http.ResponseWriter, _ *http.Request) {
	httputil.WriteError(w, http.StatusTooManyRequests, "RATE_LIMITED",
		"Too many attempts. Wait a moment and try again.")
}
