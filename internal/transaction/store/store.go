// Package store is the transactions store. Its fixed-shape statements are
// written with sqlc: the queries are in ../queries.sql and the code in
// ../sqlcdb is generated from them. dynamic.go holds the ones sqlc cannot
// express well, and says why.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"time"

	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/audit"
	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/database"
	"github.com/MrJamesThe3rd/finny/internal/org"
	"github.com/MrJamesThe3rd/finny/internal/transaction"
	"github.com/MrJamesThe3rd/finny/internal/transaction/sqlcdb"
)

var _ transaction.Repository = (*Store)(nil)

type Store struct {
	db *sql.DB
	q  *sqlcdb.Queries
}

func New(db *sql.DB) *Store {
	return &Store{db: db, q: sqlcdb.New(db)}
}

// toTransaction maps a full transaction row, with its document joined in.
func toTransaction(r sqlcdb.GetTransactionRow) *transaction.Transaction {
	tx := &transaction.Transaction{
		ID:             r.ID,
		Amount:         r.Amount,
		Type:           transaction.Type(r.Type),
		Status:         transaction.Status(r.Status),
		Description:    r.Description,
		RawDescription: r.RawDescription.String,
		Date:           r.Date,
		DocumentID:     database.UUIDPtr(r.DocumentID),
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      database.TimePtr(r.UpdatedAt),
		DeletedAt:      database.TimePtr(r.DeletedAt),
	}

	if r.DocumentID.Valid && r.DocFilename.Valid {
		tx.Document = &transaction.Document{
			ID:       r.DocumentID.UUID,
			Filename: r.DocFilename.String,
			MIMEType: r.DocMimeType.String,
		}
	}

	return tx
}

// auditFields is the opaque snapshot of a transaction written to audit_log.
func auditFields(tx *transaction.Transaction) map[string]any {
	return map[string]any{
		"amount":      tx.Amount,
		"type":        tx.Type,
		"status":      tx.Status,
		"description": tx.Description,
		"date":        tx.Date,
		"document_id": tx.DocumentID,
	}
}

// lockTransaction reads the current row FOR UPDATE inside tx. Every mutation
// needs the prior value for audit_log.old_value, and without the row lock two
// concurrent writers both record a predecessor that was already gone — which
// corrupts precisely the record audit_log exists to make trustworthy.
func lockTransaction(ctx context.Context, q *sqlcdb.Queries, id, orgID uuid.UUID) (*transaction.Transaction, error) {
	r, err := q.LockTransaction(ctx, sqlcdb.LockTransactionParams{ID: id, OrgID: orgID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, transaction.ErrNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("locking transaction: %w", err)
	}

	return &transaction.Transaction{
		ID:          id,
		Amount:      r.Amount,
		Type:        transaction.Type(r.Type),
		Status:      transaction.Status(r.Status),
		Description: r.Description,
		Date:        r.Date,
		DocumentID:  database.UUIDPtr(r.DocumentID),
	}, nil
}

// createTransaction inserts tx and fills in its id and timestamps.
func createTransaction(ctx context.Context, q *sqlcdb.Queries, tx *transaction.Transaction, orgID uuid.UUID) error {
	row, err := q.CreateTransaction(ctx, sqlcdb.CreateTransactionParams{
		Amount:         tx.Amount,
		Type:           string(tx.Type),
		Status:         string(tx.Status),
		Description:    tx.Description,
		RawDescription: tx.RawDescription,
		Date:           tx.Date,
		DocumentID:     database.NullUUID(tx.DocumentID),
		OrgID:          orgID,
	})
	if err != nil {
		return fmt.Errorf("creating transaction: %w", err)
	}

	tx.ID, tx.CreatedAt, tx.UpdatedAt = row.ID, row.CreatedAt, database.TimePtr(row.UpdatedAt)

	return nil
}

func (s *Store) CreateTransaction(ctx context.Context, tx *transaction.Transaction) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(dbTx *sql.Tx) error {
		if err := createTransaction(ctx, s.q.WithTx(dbTx), tx, orgID); err != nil {
			return err
		}

		// Creation is audited too: POST /transactions is born complete, which
		// is an assertion about invoice requirement made at birth.
		return audit.Record(ctx, dbTx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectTransaction,
			SubjectID:   tx.ID,
			Action:      audit.ActionCreate,
			NewValue:    auditFields(tx),
		})
	})
}

func (s *Store) GetTransaction(ctx context.Context, id uuid.UUID) (*transaction.Transaction, error) {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return nil, err
	}

	row, err := s.q.GetTransaction(ctx, sqlcdb.GetTransactionParams{ID: id, OrgID: orgID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, transaction.ErrNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("getting transaction: %w", err)
	}

	return toTransaction(row), nil
}

func (s *Store) UpdateTransaction(ctx context.Context, tx *transaction.Transaction) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(dbTx *sql.Tx) error {
		q := s.q.WithTx(dbTx)

		old, err := lockTransaction(ctx, q, tx.ID, orgID)
		if err != nil {
			return err
		}

		if err := q.UpdateTransaction(ctx, sqlcdb.UpdateTransactionParams{
			Amount:      tx.Amount,
			Type:        string(tx.Type),
			Status:      string(tx.Status),
			Description: tx.Description,
			ID:          tx.ID,
			OrgID:       orgID,
		}); err != nil {
			return fmt.Errorf("updating transaction: %w", err)
		}

		return audit.Record(ctx, dbTx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectTransaction,
			SubjectID:   tx.ID,
			Action:      audit.ActionUpdate,
			OldValue:    auditFields(old),
			NewValue:    auditFields(tx),
		})
	})
}

func (s *Store) UpdateStatus(ctx context.Context, id uuid.UUID, status transaction.Status) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(dbTx *sql.Tx) error {
		q := s.q.WithTx(dbTx)

		old, err := lockTransaction(ctx, q, id, orgID)
		if err != nil {
			return err
		}

		if err := q.UpdateStatus(ctx, sqlcdb.UpdateStatusParams{
			Status: string(status), ID: id, OrgID: orgID,
		}); err != nil {
			return fmt.Errorf("updating status: %w", err)
		}

		return audit.Record(ctx, dbTx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectTransaction,
			SubjectID:   id,
			Action:      audit.ActionStatusChange,
			OldValue:    map[string]any{"status": old.Status},
			NewValue:    map[string]any{"status": status},
		})
	})
}

func (s *Store) DeleteTransaction(ctx context.Context, id uuid.UUID) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(dbTx *sql.Tx) error {
		q := s.q.WithTx(dbTx)

		old, err := lockTransaction(ctx, q, id, orgID)
		if err != nil {
			return err
		}

		if err := q.SoftDeleteTransaction(ctx, sqlcdb.SoftDeleteTransactionParams{ID: id, OrgID: orgID}); err != nil {
			return fmt.Errorf("deleting transaction: %w", err)
		}

		return audit.Record(ctx, dbTx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectTransaction,
			SubjectID:   id,
			Action:      audit.ActionDelete,
			OldValue:    auditFields(old),
		})
	})
}

// AttachDocument links a document to a transaction and sets its status to complete.
// Returns ErrDocumentAlreadyAttached if the transaction already has a document;
// the locked read makes the check-then-attach atomic.
func (s *Store) AttachDocument(ctx context.Context, txID uuid.UUID, documentID uuid.UUID) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(dbTx *sql.Tx) error {
		q := s.q.WithTx(dbTx)

		old, err := lockTransaction(ctx, q, txID, orgID)
		if err != nil {
			return err
		}

		if old.DocumentID != nil {
			return transaction.ErrDocumentAlreadyAttached
		}

		if err := q.AttachDocument(ctx, sqlcdb.AttachDocumentParams{
			DocumentID: documentID, ID: txID, OrgID: orgID,
		}); err != nil {
			return fmt.Errorf("attaching document: %w", err)
		}

		return audit.Record(ctx, dbTx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectTransaction,
			SubjectID:   txID,
			Action:      audit.ActionAttach,
			OldValue:    map[string]any{"status": old.Status, "document_id": nil},
			NewValue:    map[string]any{"status": transaction.StatusComplete, "document_id": documentID},
		})
	})
}

// DetachDocument clears the document link from a transaction and resets its status to pending_invoice.
func (s *Store) DetachDocument(ctx context.Context, txID uuid.UUID) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(dbTx *sql.Tx) error {
		q := s.q.WithTx(dbTx)

		old, err := lockTransaction(ctx, q, txID, orgID)
		if err != nil {
			return err
		}

		if err := q.DetachDocument(ctx, sqlcdb.DetachDocumentParams{ID: txID, OrgID: orgID}); err != nil {
			return fmt.Errorf("detaching document: %w", err)
		}

		return audit.Record(ctx, dbTx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectTransaction,
			SubjectID:   txID,
			Action:      audit.ActionDetach,
			OldValue:    map[string]any{"status": old.Status, "document_id": old.DocumentID},
			NewValue:    map[string]any{"status": transaction.StatusPendingInvoice, "document_id": nil},
		})
	})
}

// importLockKey is org-scoped: hashing the date range alone made two
// organizations importing overlapping periods serialize on one lock.
func importLockKey(orgID uuid.UUID, minDate, maxDate time.Time) int64 {
	h := fnv.New64a()
	h.Write(orgID[:])
	h.Write([]byte{0})
	h.Write([]byte(minDate.Format(time.DateOnly)))
	h.Write([]byte{0})
	h.Write([]byte(maxDate.Format(time.DateOnly)))

	return int64(h.Sum64())
}

type importTx struct {
	tx      *sql.Tx
	q       *sqlcdb.Queries
	orgID   uuid.UUID
	actorID uuid.UUID
}

func (s *Store) BeginImport(ctx context.Context, minDate, maxDate time.Time) (transaction.ImportTx, error) {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return nil, err
	}

	dbTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("beginning import tx: %w", err)
	}

	q := s.q.WithTx(dbTx)

	if err := q.ImportLock(ctx, importLockKey(orgID, minDate, maxDate)); err != nil {
		dbTx.Rollback() //nolint:errcheck
		return nil, fmt.Errorf("acquiring import lock: %w", err)
	}

	return &importTx{tx: dbTx, q: q, orgID: orgID, actorID: auth.UserID(ctx)}, nil
}

func (itx *importTx) Commit() error   { return itx.tx.Commit() }
func (itx *importTx) Rollback() error { return itx.tx.Rollback() }

func (itx *importTx) FindDuplicates(ctx context.Context, params []transaction.CreateParams) ([]*transaction.Transaction, error) {
	if len(params) == 0 {
		return nil, nil
	}

	type lookupKey struct {
		Date           string
		Amount         int64
		Type           transaction.Type
		RawDescription string
	}

	minDate := params[0].Date
	maxDate := params[0].Date
	keySet := make(map[lookupKey]struct{}, len(params))

	for _, p := range params {
		if p.Date.Before(minDate) {
			minDate = p.Date
		}

		if p.Date.After(maxDate) {
			maxDate = p.Date
		}

		keySet[lookupKey{
			Date:           p.Date.Format(time.DateOnly),
			Amount:         p.Amount,
			Type:           p.Type,
			RawDescription: p.RawDescription,
		}] = struct{}{}
	}

	rows, err := itx.q.FindInDateRange(ctx, sqlcdb.FindInDateRangeParams{
		OrgID: itx.orgID, MinDate: minDate, MaxDate: maxDate,
	})
	if err != nil {
		return nil, fmt.Errorf("finding duplicates: %w", err)
	}

	var duplicates []*transaction.Transaction

	for _, r := range rows {
		tx := toTransaction(sqlcdb.GetTransactionRow(r))

		k := lookupKey{
			Date:           tx.Date.Format(time.DateOnly),
			Amount:         tx.Amount,
			Type:           tx.Type,
			RawDescription: tx.RawDescription,
		}

		if _, found := keySet[k]; found {
			duplicates = append(duplicates, tx)
		}
	}

	return duplicates, nil
}

func (itx *importTx) CreateTransactions(ctx context.Context, txs []*transaction.Transaction) error {
	for _, tx := range txs {
		if err := createTransaction(ctx, itx.q, tx, itx.orgID); err != nil {
			return err
		}
	}

	if len(txs) == 0 {
		return nil
	}

	// One audit row for the batch, not one per transaction.
	return audit.Record(ctx, itx.tx, audit.Entry{
		OrgID:       itx.orgID,
		ActorUserID: itx.actorID,
		SubjectType: audit.SubjectImportBatch,
		SubjectID:   uuid.New(),
		Action:      audit.ActionCreate,
		NewValue:    map[string]any{"count": len(txs)},
	})
}
