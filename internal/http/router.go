package http

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/MrJamesThe3rd/finny/internal/authz"
	authHandler "github.com/MrJamesThe3rd/finny/internal/http/auth"
	documentHandler "github.com/MrJamesThe3rd/finny/internal/http/document"
	"github.com/MrJamesThe3rd/finny/internal/http/export"
	"github.com/MrJamesThe3rd/finny/internal/http/importcsv"
	auditHandler "github.com/MrJamesThe3rd/finny/internal/http/instanceaudit"
	inviteHandler "github.com/MrJamesThe3rd/finny/internal/http/invite"
	"github.com/MrJamesThe3rd/finny/internal/http/matching"
	finnyMiddleware "github.com/MrJamesThe3rd/finny/internal/http/middleware"
	orgHandler "github.com/MrJamesThe3rd/finny/internal/http/org"
	"github.com/MrJamesThe3rd/finny/internal/http/transaction"
)

// Config holds router-level options. Kept separate from the config package
// so the http package does not import config.
type Config struct {
	JWTSecret         string
	CORSAllowedOrigin string

	// TrustedProxies are the CIDRs of reverse proxies in front of the API.
	// Empty means clients connect directly. See middleware.ClientIP.
	TrustedProxies []string

	RateLimit RateLimit
}

// RateLimit throttles the unauthenticated auth endpoints. Zero fields take
// the defaults below.
type RateLimit struct {
	// PerIP caps requests to /auth/* from one client address.
	PerIP       int
	PerIPWindow time.Duration

	// PerLogin caps login attempts against one login name, from any address.
	// It also lets anyone delay one account's sign-in by spending its budget;
	// that is the usual price of stopping distributed guessing.
	PerLogin       int
	PerLoginWindow time.Duration
}

func (rl RateLimit) withDefaults() RateLimit {
	if rl.PerIP == 0 {
		rl.PerIP, rl.PerIPWindow = 20, time.Minute
	}

	if rl.PerLogin == 0 {
		rl.PerLogin, rl.PerLoginWindow = 10, 15*time.Minute
	}

	return rl
}

const (
	// maxJSONBody bounds every non-upload request body.
	maxJSONBody = 1 << 20
	// maxUpload is the largest document upload; CSV imports are capped lower.
	maxUpload = 50 << 20
	maxImport = 10 << 20
)

func New(
	transactionsV1 *transaction.Handler,
	importV1 *importcsv.Handler,
	matchingV1 *matching.Handler,
	exportV1 *export.Handler,
	documentV1 *documentHandler.Handler,
	authV1 *authHandler.Handler,
	orgV1 *orgHandler.Handler,
	inviteV1 *inviteHandler.Handler,
	auditV1 *auditHandler.Handler,
	memberships finnyMiddleware.MembershipGetter,
	cfg Config,
) http.Handler {
	router := chi.NewRouter()

	limits := cfg.RateLimit.withDefaults()

	router.Use(finnyMiddleware.ClientIP(cfg.TrustedProxies))
	router.Use(middleware.Logger)
	router.Use(middleware.Recoverer)
	router.Use(finnyMiddleware.SecurityHeaders)
	router.Use(finnyMiddleware.LimitBody(maxJSONBody, maxUpload))
	router.Use(cors.Handler(cors.Options{
		AllowedOrigins: []string{cfg.CORSAllowedOrigin},
		AllowedMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		// Without X-Org-ID here every scoped browser request fails preflight
		// before it reaches Go. curl does not preflight, so curl cannot catch
		// a regression here.
		AllowedHeaders: []string{"Authorization", "Content-Type", finnyMiddleware.OrgHeader},
	}))

	// Handle OPTIONS preflight for all routes (CORS middleware responds before routing)
	router.Options("/*", func(w http.ResponseWriter, r *http.Request) {})

	// One limiter for every route that checks a password, so attempts on
	// one account add up across them.
	checkPassword := finnyMiddleware.LimitByLogin(limits.PerLogin, limits.PerLoginWindow)

	// Public auth routes — no JWT required
	router.Route("/api/v1/auth", func(r chi.Router) {
		r.Use(finnyMiddleware.LimitByIP(limits.PerIP, limits.PerIPWindow))
		authV1.PublicRoutes(r, checkPassword)
	})

	// The invited person's side: no JWT, so rate-limited like sign-in.
	router.Route("/api/v1/invites", func(r chi.Router) {
		r.Use(middleware.AllowContentType("application/json"))
		r.Use(finnyMiddleware.LimitByIP(limits.PerIP, limits.PerIPWindow))
		inviteV1.PublicRoutes(r, checkPassword)
	})

	// All other routes require a valid JWT
	router.Group(func(r chi.Router) {
		r.Use(finnyMiddleware.RequireAuth(cfg.JWTSecret))

		r.Route("/api/v1", func(r chi.Router) {
			// Admin-only user management. Platform admin is a separate
			// authorization system: it manages users and grants access to no
			// organization's books.
			r.Route("/admin/users", func(r chi.Router) {
				r.Use(finnyMiddleware.RequireAdmin)
				authV1.AdminRoutes(r)
			})

			r.Route("/admin/audit", func(r chi.Router) {
				r.Use(finnyMiddleware.RequireAdmin)
				auditV1.Routes(r)
			})

			r.Route("/admin/orgs", func(r chi.Router) {
				r.Use(finnyMiddleware.RequireAdmin)
				orgV1.AdminRoutes(r)
			})

			r.Route("/orgs", func(r chi.Router) {
				r.Use(middleware.AllowContentType("application/json"))

				// Outside RequireOrg: a user with no organization yet must be
				// able to list and create one.
				orgV1.Routes(r)

				// The organization in X-Org-ID: its name, NIF, and deletion.
				r.Route("/current", func(r chi.Router) {
					r.Use(finnyMiddleware.RequireOrg(memberships))
					orgV1.CurrentRoutes(r)
				})

				r.Route("/invites", func(r chi.Router) {
					r.Use(finnyMiddleware.RequireOrg(memberships))
					r.Use(finnyMiddleware.RequirePermission(authz.Perm("members", "read")))
					inviteV1.OrgRoutes(r)
				})

				r.Route("/members", func(r chi.Router) {
					r.Use(finnyMiddleware.RequireOrg(memberships))
					// Seeing the members is the floor; acting on one also
					// needs members:<their role>, checked in the handler.
					r.Use(finnyMiddleware.RequirePermission(authz.Perm("members", "read")))
					orgV1.MemberRoutes(r)
				})
			})

			// Everything below is scoped to the organization in X-Org-ID.
			r.Group(func(r chi.Router) {
				r.Use(finnyMiddleware.RequireOrg(memberships))

				r.Route("/transactions", func(r chi.Router) {
					// Uploads are multipart, so they stay outside the
					// JSON-only group below, which would refuse them with 415.
					r.Route("/{id}/document", documentV1.TransactionDocumentRoutes)

					r.Group(func(r chi.Router) {
						r.Use(middleware.AllowContentType("application/json"))
						transactionsV1.Routes(r)
					})
				})

				r.Route("/import", func(r chi.Router) {
					// The confirm step posts back every row of the file as
					// JSON, so both kinds of body get the import cap.
					r.Use(finnyMiddleware.LimitBody(maxImport, maxImport))
					r.Use(finnyMiddleware.RequirePermission(authz.Perm("import", "run")))
					importV1.Routes(r)
				})

				r.Route("/matching", func(r chi.Router) {
					matchingV1.Routes(r)
				})

				r.Route("/export", func(r chi.Router) {
					r.Use(finnyMiddleware.RequirePermission(authz.Perm("export", "run")))
					exportV1.Routes(r)
				})

				r.Route("/backends", func(r chi.Router) {
					r.Use(middleware.AllowContentType("application/json"))
					documentV1.BackendRoutes(r)
				})
			})
		})
	})

	return router
}
