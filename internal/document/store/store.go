// Package store is the documents and backends store, written with sqlc: the
// queries are in ../queries.sql and the code in ../sqlcdb is generated from
// them.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/audit"
	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/database"
	"github.com/MrJamesThe3rd/finny/internal/document"
	"github.com/MrJamesThe3rd/finny/internal/document/sqlcdb"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

var _ document.Repository = (*Store)(nil)

type Store struct {
	db *sql.DB
	q  *sqlcdb.Queries
}

func New(db *sql.DB) *Store {
	return &Store{db: db, q: sqlcdb.New(db)}
}

// auditBackend is the snapshot of a backend written to audit_log. It never
// includes config: that JSONB holds the backend's credentials, and audit_log
// is read far more widely than document_backends.
func auditBackend(cfg *document.BackendConfig) map[string]any {
	return map[string]any{
		"type":    cfg.Type,
		"name":    cfg.Name,
		"enabled": cfg.Enabled,
	}
}

// Backend operations

func (s *Store) ListBackends(ctx context.Context) ([]document.BackendConfig, error) {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := s.q.ListBackends(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing backends: %w", err)
	}

	var backends []document.BackendConfig
	for _, r := range rows {
		backends = append(backends, document.BackendConfig(r))
	}

	return backends, nil
}

func (s *Store) ListEnabledBackends(ctx context.Context) ([]document.BackendConfig, error) {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := s.q.ListEnabledBackends(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing backends: %w", err)
	}

	var backends []document.BackendConfig
	for _, r := range rows {
		backends = append(backends, document.BackendConfig(r))
	}

	return backends, nil
}

func (s *Store) GetBackend(ctx context.Context, id uuid.UUID) (*document.BackendConfig, error) {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return nil, err
	}

	row, err := s.q.GetBackend(ctx, sqlcdb.GetBackendParams{ID: id, OrgID: orgID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, document.ErrBackendNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("getting backend: %w", err)
	}

	b := document.BackendConfig(row)

	return &b, nil
}

func (s *Store) CreateBackend(ctx context.Context, cfg *document.BackendConfig) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		row, err := s.q.WithTx(tx).CreateBackend(ctx, sqlcdb.CreateBackendParams{
			OrgID:   orgID,
			Type:    cfg.Type,
			Name:    cfg.Name,
			Config:  cfg.Config,
			Enabled: cfg.Enabled,
		})
		if err != nil {
			return fmt.Errorf("creating backend: %w", err)
		}

		cfg.ID, cfg.CreatedAt = row.ID, row.CreatedAt

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectBackend,
			SubjectID:   cfg.ID,
			Action:      audit.ActionCreate,
			NewValue:    auditBackend(cfg),
		})
	})
}

func (s *Store) UpdateBackend(ctx context.Context, id uuid.UUID, name *string, config json.RawMessage, enabled *bool) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)

		old, err := lockBackend(ctx, q, id, orgID)
		if err != nil {
			return err
		}

		params := sqlcdb.UpdateBackendParams{
			Name:   database.NullString(name),
			Config: config, // nil leaves config as it is
			ID:     id,
			OrgID:  orgID,
		}
		if enabled != nil {
			params.Enabled = sql.NullBool{Bool: *enabled, Valid: true}
		}

		if err := q.UpdateBackend(ctx, params); err != nil {
			return fmt.Errorf("updating backend: %w", err)
		}

		next := *old
		if name != nil {
			next.Name = *name
		}

		if enabled != nil {
			next.Enabled = *enabled
		}

		newValue := auditBackend(&next)
		newValue["config_changed"] = config != nil

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectBackend,
			SubjectID:   id,
			Action:      audit.ActionUpdate,
			OldValue:    auditBackend(old),
			NewValue:    newValue,
		})
	})
}

func (s *Store) DeleteBackend(ctx context.Context, id uuid.UUID) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)

		old, err := lockBackend(ctx, q, id, orgID)
		if err != nil {
			return err
		}

		if err := q.DeleteBackend(ctx, sqlcdb.DeleteBackendParams{ID: id, OrgID: orgID}); err != nil {
			return fmt.Errorf("deleting backend: %w", err)
		}

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectBackend,
			SubjectID:   id,
			Action:      audit.ActionDelete,
			OldValue:    auditBackend(old),
		})
	})
}

// lockBackend reads a backend FOR UPDATE, giving both the org check and the
// prior value for audit_log.old_value.
func lockBackend(ctx context.Context, q *sqlcdb.Queries, id, orgID uuid.UUID) (*document.BackendConfig, error) {
	row, err := q.LockBackend(ctx, sqlcdb.LockBackendParams{ID: id, OrgID: orgID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, document.ErrBackendNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("locking backend: %w", err)
	}

	return &document.BackendConfig{ID: row.ID, Type: row.Type, Name: row.Name, Enabled: row.Enabled}, nil
}

func (s *Store) BackendHasDocuments(ctx context.Context, backendID uuid.UUID) (bool, error) {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return false, err
	}

	exists, err := s.q.BackendHasDocuments(ctx, sqlcdb.BackendHasDocumentsParams{BackendID: backendID, OrgID: orgID})
	if err != nil {
		return false, fmt.Errorf("checking backend documents: %w", err)
	}

	return exists, nil
}

// Document operations

func (s *Store) CreateDocument(ctx context.Context, doc *document.Document) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		row, err := s.q.WithTx(tx).CreateDocument(ctx, sqlcdb.CreateDocumentParams{
			OrgID: orgID, Filename: doc.Filename, MimeType: doc.MIMEType,
		})
		if err != nil {
			return fmt.Errorf("creating document: %w", err)
		}

		doc.ID, doc.CreatedAt = row.ID, row.CreatedAt

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectDocument,
			SubjectID:   doc.ID,
			Action:      audit.ActionCreate,
			NewValue:    map[string]any{"filename": doc.Filename, "mime_type": doc.MIMEType},
		})
	})
}

func (s *Store) GetDocument(ctx context.Context, id uuid.UUID) (*document.Document, error) {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return nil, err
	}

	row, err := s.q.GetDocument(ctx, sqlcdb.GetDocumentParams{ID: id, OrgID: orgID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, document.ErrDocumentNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("getting document: %w", err)
	}

	return &document.Document{ID: row.ID, Filename: row.Filename, MIMEType: row.MimeType, CreatedAt: row.CreatedAt}, nil
}

func (s *Store) DeleteDocument(ctx context.Context, id uuid.UUID) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)

		old, err := q.LockDocument(ctx, sqlcdb.LockDocumentParams{ID: id, OrgID: orgID})
		if errors.Is(err, sql.ErrNoRows) {
			return document.ErrDocumentNotFound
		}

		if err != nil {
			return fmt.Errorf("locking document: %w", err)
		}

		if err := q.DeleteDocument(ctx, sqlcdb.DeleteDocumentParams{ID: id, OrgID: orgID}); err != nil {
			return fmt.Errorf("deleting document: %w", err)
		}

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectDocument,
			SubjectID:   id,
			Action:      audit.ActionDelete,
			OldValue:    map[string]any{"filename": old.Filename, "mime_type": old.MimeType},
		})
	})
}

func (s *Store) PurgeDocument(ctx context.Context, id uuid.UUID) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	if err := s.q.DeleteDocument(ctx, sqlcdb.DeleteDocumentParams{ID: id, OrgID: orgID}); err != nil {
		return fmt.Errorf("purging document: %w", err)
	}

	return nil
}

// Location operations

func (s *Store) AddLocation(ctx context.Context, loc *document.Location) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	id, err := s.q.AddLocation(ctx, sqlcdb.AddLocationParams{
		DocumentID: loc.DocumentID, BackendID: loc.BackendID, Key: loc.Key, OrgID: orgID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return document.ErrDocumentNotFound
	}

	if err != nil {
		return fmt.Errorf("adding location: %w", err)
	}

	loc.ID = id

	return nil
}

func (s *Store) ListLocations(ctx context.Context, documentID uuid.UUID) ([]document.Location, error) {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := s.q.ListLocations(ctx, sqlcdb.ListLocationsParams{DocumentID: documentID, OrgID: orgID})
	if err != nil {
		return nil, fmt.Errorf("listing locations: %w", err)
	}

	var locs []document.Location
	for _, r := range rows {
		locs = append(locs, document.Location(r))
	}

	return locs, nil
}
