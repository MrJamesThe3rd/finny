package storetest

// Round trips through the stores' less travelled paths: what the isolation
// tests do not reach. Each writes through the store and reads back through
// it, so a column mapped to the wrong field, or a NULL read as a zero, fails
// here.

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/MrJamesThe3rd/finny/internal/audit"
	"github.com/MrJamesThe3rd/finny/internal/auth"
	authstore "github.com/MrJamesThe3rd/finny/internal/auth/store"
	"github.com/MrJamesThe3rd/finny/internal/document"
	docstore "github.com/MrJamesThe3rd/finny/internal/document/store"
	"github.com/MrJamesThe3rd/finny/internal/transaction"
	txstore "github.com/MrJamesThe3rd/finny/internal/transaction/store"
)

func TestAuthStore_RefreshTokens(t *testing.T) {
	t.Parallel()
	requireDB(t)

	ctx := context.Background()
	store := authstore.New(testDB)
	userID := insertUser(t)

	newToken := func() *auth.RefreshToken {
		return &auth.RefreshToken{
			ID:        uuid.New(),
			UserID:    userID,
			TokenHash: "hash-" + uuid.NewString(),
			ExpiresAt: time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond),
			CreatedAt: time.Now().UTC().Truncate(time.Microsecond),
		}
	}

	first, second := newToken(), newToken()
	require.NoError(t, store.CreateRefreshToken(ctx, first))
	require.NoError(t, store.CreateRefreshToken(ctx, second))

	got, err := store.GetRefreshToken(ctx, first.TokenHash)
	require.NoError(t, err)
	assert.Equal(t, first.ID, got.ID)
	assert.Equal(t, userID, got.UserID)
	assert.True(t, first.ExpiresAt.Equal(got.ExpiresAt))
	assert.Nil(t, got.RevokedAt)

	require.NoError(t, store.RevokeRefreshToken(ctx, first.TokenHash))
	assert.ErrorIs(t, store.RevokeRefreshToken(ctx, first.TokenHash), auth.ErrTokenNotFound, "already revoked")

	got, err = store.GetRefreshToken(ctx, first.TokenHash)
	require.NoError(t, err)
	assert.NotNil(t, got.RevokedAt)

	require.NoError(t, store.RevokeAllRefreshTokens(ctx, userID))

	got, err = store.GetRefreshToken(ctx, second.TokenHash)
	require.NoError(t, err)
	assert.NotNil(t, got.RevokedAt)

	_, err = store.GetRefreshToken(ctx, "no-such-hash")
	assert.ErrorIs(t, err, auth.ErrTokenNotFound)
}

func TestAuthStore_UserFields(t *testing.T) {
	t.Parallel()
	requireDB(t)

	ctx := context.Background()
	store := authstore.New(testDB)

	u := newAccount(uuid.NewString()[:8])
	u.PasswordHash = "$2a$10$hash"
	u.IsAdmin = true
	require.NoError(t, store.CreateUser(asAdmin(), u))

	got, err := store.GetUserByID(ctx, u.ID)
	require.NoError(t, err)
	assert.Equal(t, u.Email, got.Email)
	assert.Equal(t, u.Username, got.Username)
	assert.Equal(t, u.Name, got.Name)
	assert.Equal(t, u.PasswordHash, got.PasswordHash)
	assert.True(t, got.IsAdmin)
	assert.Nil(t, got.LastLoginAt)

	require.NoError(t, store.UpdateLastLogin(ctx, u.ID))

	got, err = store.GetUserByID(ctx, u.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.LastLoginAt)

	users, err := store.ListUsers(ctx)
	require.NoError(t, err)

	var listed *auth.User

	for _, l := range users {
		if l.ID == u.ID {
			listed = l
		}
	}

	require.NotNil(t, listed, "the new user is in the list")
	assert.Equal(t, u.Username, listed.Username)
	assert.NotNil(t, listed.LastLoginAt)
	assert.Empty(t, listed.PasswordHash, "a list never carries password hashes")

	_, err = store.GetUserByID(ctx, uuid.New())
	assert.ErrorIs(t, err, auth.ErrUserNotFound)
}

func TestTransactionStore_FieldsRoundTrip(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	tn := newTenant(t, "Round trip")
	tx := newTransaction(t, store, tn)

	got, err := store.GetTransaction(tn.Ctx, tx.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(-6400), got.Amount)
	assert.Equal(t, transaction.TypeExpense, got.Type)
	assert.Equal(t, transaction.StatusPendingInvoice, got.Status)
	assert.Equal(t, "PA Gondomar", got.Description)
	assert.Equal(t, "COMPRA PA GONDOMAR", got.RawDescription)
	assert.True(t, tx.Date.Equal(got.Date))
	assert.Nil(t, got.DocumentID)
	assert.Nil(t, got.Document)
	assert.Nil(t, got.DeletedAt)
	assert.NotNil(t, got.UpdatedAt)

	got.Amount, got.Description, got.Status = 12345, "Renamed", transaction.StatusDraft
	require.NoError(t, store.UpdateTransaction(tn.Ctx, got))

	again, err := store.GetTransaction(tn.Ctx, tx.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(12345), again.Amount)
	assert.Equal(t, "Renamed", again.Description)
	assert.Equal(t, transaction.StatusDraft, again.Status)

	// The column is INTEGER: an amount past it is refused, never wrapped.
	again.Amount = math.MaxInt32 + 1
	require.Error(t, store.UpdateTransaction(tn.Ctx, again))

	stored, err := store.GetTransaction(tn.Ctx, tx.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(12345), stored.Amount)
}

func TestTransactionStore_DocumentIsJoined(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	docs := docstore.New(testDB)
	tn := newTenant(t, "Documents")
	tx := newTransaction(t, store, tn)

	doc := document.Document{Filename: "fatura.pdf", MIMEType: "application/pdf"}
	require.NoError(t, docs.CreateDocument(tn.Ctx, &doc))

	require.NoError(t, store.AttachDocument(tn.Ctx, tx.ID, doc.ID))
	assert.ErrorIs(t, store.AttachDocument(tn.Ctx, tx.ID, doc.ID), transaction.ErrDocumentAlreadyAttached)

	got, err := store.GetTransaction(tn.Ctx, tx.ID)
	require.NoError(t, err)
	assert.Equal(t, transaction.StatusComplete, got.Status)
	require.NotNil(t, got.DocumentID)
	assert.Equal(t, doc.ID, *got.DocumentID)
	require.NotNil(t, got.Document)
	assert.Equal(t, transaction.Document{ID: doc.ID, Filename: "fatura.pdf", MIMEType: "application/pdf"}, *got.Document)

	listed, err := store.ListTransactions(tn.Ctx, transaction.ListFilter{IDs: []uuid.UUID{tx.ID}})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, got.Document, listed[0].Document, "the list joins the document the same way")

	require.NoError(t, store.DetachDocument(tn.Ctx, tx.ID))

	got, err = store.GetTransaction(tn.Ctx, tx.ID)
	require.NoError(t, err)
	assert.Equal(t, transaction.StatusPendingInvoice, got.Status)
	assert.Nil(t, got.DocumentID)
	assert.Nil(t, got.Document)
}

func TestTransactionStore_Import(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	tn := newTenant(t, "Import")
	day := func(d int) time.Time { return time.Date(2026, 3, d, 0, 0, 0, 0, time.UTC) }

	existing := &transaction.Transaction{
		Amount: -2315, Type: transaction.TypeExpense, Status: transaction.StatusPendingInvoice,
		Description: "Pingo Doce", RawDescription: "COMPRA PINGO DOCE", Date: day(4),
	}
	require.NoError(t, store.CreateTransaction(tn.Ctx, existing))

	itx, err := store.BeginImport(tn.Ctx, day(1), day(10))
	require.NoError(t, err)

	t.Cleanup(func() { _ = itx.Rollback() })

	dups, err := itx.FindDuplicates(tn.Ctx, []transaction.CreateParams{
		{Amount: -2315, Type: transaction.TypeExpense, RawDescription: "COMPRA PINGO DOCE", Date: day(4)},
		{Amount: -2315, Type: transaction.TypeExpense, RawDescription: "COMPRA PINGO DOCE", Date: day(5)},
		{Amount: 100, Type: transaction.TypeIncome, RawDescription: "OTHER", Date: day(9)},
	})
	require.NoError(t, err)
	require.Len(t, dups, 1, "only the same day, amount, type and raw description is a duplicate")
	assert.Equal(t, existing.ID, dups[0].ID)
	assert.Equal(t, "Pingo Doce", dups[0].Description)

	fresh := []*transaction.Transaction{
		{Amount: 100, Type: transaction.TypeIncome, Status: transaction.StatusDraft, Description: "A", RawDescription: "RAW A", Date: day(6)},
		{Amount: -200, Type: transaction.TypeExpense, Status: transaction.StatusDraft, Description: "B", Date: day(7)},
	}
	require.NoError(t, itx.CreateTransactions(tn.Ctx, fresh))
	require.NoError(t, itx.Commit())

	for _, f := range fresh {
		require.NotEqual(t, uuid.Nil, f.ID)

		got, err := store.GetTransaction(tn.Ctx, f.ID)
		require.NoError(t, err)
		assert.Equal(t, f.Amount, got.Amount)
		assert.Equal(t, f.RawDescription, got.RawDescription)
	}

	var batches int
	require.NoError(t, testDB.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM audit_log WHERE org_id = $1 AND subject_type = $2`,
		tn.OrgID, audit.SubjectImportBatch).Scan(&batches))
	assert.Equal(t, 1, batches, "one audit row for the batch")
}

func TestDocumentStore_UpdateBackendPartially(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := docstore.New(testDB)
	tn := newTenant(t, "Backends")
	cfg, _ := newBackendAndDocument(t, store, tn)

	name := "renamed"
	require.NoError(t, store.UpdateBackend(tn.Ctx, cfg.ID, &name, nil, nil))

	got, err := store.GetBackend(tn.Ctx, cfg.ID)
	require.NoError(t, err)
	assert.Equal(t, "renamed", got.Name)
	assert.JSONEq(t, `{"base_path":"docs"}`, string(got.Config), "no config leaves it as it was")
	assert.True(t, got.Enabled)

	disabled := false
	require.NoError(t, store.UpdateBackend(tn.Ctx, cfg.ID, nil, json.RawMessage(`{"base_path":"other"}`), &disabled))

	got, err = store.GetBackend(tn.Ctx, cfg.ID)
	require.NoError(t, err)
	assert.Equal(t, "renamed", got.Name)
	assert.JSONEq(t, `{"base_path":"other"}`, string(got.Config))
	assert.False(t, got.Enabled)

	assert.ErrorIs(t, store.UpdateBackend(tn.Ctx, uuid.New(), &name, nil, nil), document.ErrBackendNotFound)
}
