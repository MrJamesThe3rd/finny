package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"github.com/MrJamesThe3rd/finny/internal/auth"
	authStore "github.com/MrJamesThe3rd/finny/internal/auth/store"
	"github.com/MrJamesThe3rd/finny/internal/config"
	"github.com/MrJamesThe3rd/finny/internal/database"
	"github.com/MrJamesThe3rd/finny/internal/document"
	"github.com/MrJamesThe3rd/finny/internal/document/local"
	"github.com/MrJamesThe3rd/finny/internal/document/paperless"
	docStore "github.com/MrJamesThe3rd/finny/internal/document/store"
	"github.com/MrJamesThe3rd/finny/internal/export"
	finnyHttp "github.com/MrJamesThe3rd/finny/internal/http"
	authHandler "github.com/MrJamesThe3rd/finny/internal/http/auth"
	docHandler "github.com/MrJamesThe3rd/finny/internal/http/document"
	exportHandler "github.com/MrJamesThe3rd/finny/internal/http/export"
	importHandler "github.com/MrJamesThe3rd/finny/internal/http/importcsv"
	auditHandler "github.com/MrJamesThe3rd/finny/internal/http/instanceaudit"
	inviteHandler "github.com/MrJamesThe3rd/finny/internal/http/invite"
	matchingHandler "github.com/MrJamesThe3rd/finny/internal/http/matching"
	orgHandler "github.com/MrJamesThe3rd/finny/internal/http/org"
	txHandler "github.com/MrJamesThe3rd/finny/internal/http/transaction"
	"github.com/MrJamesThe3rd/finny/internal/importer"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit"
	"github.com/MrJamesThe3rd/finny/internal/invite"
	inviteStore "github.com/MrJamesThe3rd/finny/internal/invite/store"
	"github.com/MrJamesThe3rd/finny/internal/matching"
	matchingStore "github.com/MrJamesThe3rd/finny/internal/matching/store"
	"github.com/MrJamesThe3rd/finny/internal/org"
	orgStore "github.com/MrJamesThe3rd/finny/internal/org/store"
	"github.com/MrJamesThe3rd/finny/internal/transaction"
	txStore "github.com/MrJamesThe3rd/finny/internal/transaction/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	db, err := database.New(cfg.ConnectionString())
	if err != nil {
		slog.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if cfg.DB.MigrateOnStart {
		if err := database.Migrate(context.Background(), db); err != nil {
			slog.Error("failed to migrate database", "error", err)
			os.Exit(1)
		}
	}

	backends := document.NewRegistry()
	backends.Register("paperless", paperless.Backends{AllowPrivate: cfg.Storage.AllowPrivateBackendHosts}.New)
	backends.Register("local", local.Backends{Root: cfg.Storage.LocalRoot}.New)

	var (
		authService        = auth.NewService(authStore.New(db), cfg.Auth.JWTSecret, cfg.Auth.AccessTokenExpiry, cfg.Auth.RefreshTokenExpiry)
		orgService         = org.NewService(orgStore.New(db))
		inviteService      = invite.NewService(inviteStore.New(db), authService)
		transactionService = transaction.NewService(txStore.New(db))
		matchingService    = matching.NewService(matchingStore.New(db))
		importService      = importer.NewService()
		documentService    = document.NewService(docStore.New(db), backends)
		exportService      = export.NewService(transactionService, documentService)
	)

	var (
		authH        = authHandler.NewHandler(authService)
		orgH         = orgHandler.NewHandler(orgService)
		inviteH      = inviteHandler.NewHandler(inviteService, authService)
		auditH       = auditHandler.NewHandler(instanceaudit.NewLog(db))
		transactionH = txHandler.NewHandler(transactionService)
		importH      = importHandler.NewHandler(importService, transactionService, matchingService)
		matchingH    = matchingHandler.NewHandler(matchingService)
		exportH      = exportHandler.NewHandler(exportService)
		documentH    = docHandler.NewHandler(documentService, transactionService, backends)
	)

	router := finnyHttp.New(
		transactionH,
		importH,
		matchingH,
		exportH,
		documentH,
		authH,
		orgH,
		inviteH,
		auditH,
		orgService,
		finnyHttp.Config{
			JWTSecret:         cfg.Auth.JWTSecret,
			CORSAllowedOrigin: cfg.Auth.CORSAllowedOrigin,
			TrustedProxies:    cfg.Auth.TrustedProxies,
		},
	)

	port := fmt.Sprintf(":%d", cfg.App.Port)
	slog.Info("starting server", "port", port)

	if err := http.ListenAndServe(port, router); err != nil {
		slog.Error("server failed", "error", err)
		os.Exit(1)
	}
}
