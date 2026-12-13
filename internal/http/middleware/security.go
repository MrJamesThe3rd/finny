package middleware

import (
	"mime"
	"net/http"

	"github.com/MrJamesThe3rd/finny/internal/httputil"
)

// SecurityHeaders sets the headers every API response should carry:
//   - nosniff stops a browser from treating a JSON or document response as
//     something it could run;
//   - no-referrer keeps URLs, such as invite links, out of other sites' logs;
//   - no-store keeps financial data out of browser and proxy caches.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// LimitBody caps request bodies: multipart uploads at multipartMax, anything
// else at otherMax. A body that declares a larger Content-Length is refused
// with 413 before it is read. One that does not declare its length is cut off
// at the cap, which the handler then sees as a malformed body.
//
// Nested uses narrow the cap: the smaller limit wins.
func LimitBody(otherMax, multipartMax int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := otherMax
			if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType == "multipart/form-data" {
				limit = multipartMax
			}

			if r.ContentLength > limit {
				httputil.WriteError(w, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE",
					"The request body is too large.")

				return
			}

			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	}
}
