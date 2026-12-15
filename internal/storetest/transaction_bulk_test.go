package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/MrJamesThe3rd/finny/internal/audit"
	"github.com/MrJamesThe3rd/finny/internal/org"
	"github.com/MrJamesThe3rd/finny/internal/transaction"
	txstore "github.com/MrJamesThe3rd/finny/internal/transaction/store"
)

// requireNotFound asserts err names exactly want as the missing ids.
func requireNotFound(t *testing.T, err error, want ...uuid.UUID) {
	t.Helper()

	require.ErrorIs(t, err, transaction.ErrNotFound)

	notFound, ok := errors.AsType[*transaction.NotFoundError](err)
	require.True(t, ok, "want a *NotFoundError, got %T", err)
	assert.Equal(t, want, notFound.IDs)
}

func statusOf(t *testing.T, store *txstore.Store, tn tenant, id uuid.UUID) transaction.Status {
	t.Helper()

	got, err := store.GetTransaction(tn.Ctx, id)
	require.NoError(t, err)

	return got.Status
}

// Another organization's ids look exactly like ids that do not exist, and a
// request that names even one of them changes nothing in either organization.
func TestTransactionStore_BulkIsolation(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	orgA := newTenant(t, "Bulk Org A")
	orgB := newTenant(t, "Bulk Org B")

	a := newTransaction(t, store, orgA)
	b := newTransaction(t, store, orgB)

	t.Run("StatusOnlyTheOtherOrgs", func(t *testing.T) {
		err := store.UpdateStatuses(orgB.Ctx, []uuid.UUID{a.ID}, transaction.StatusNoInvoice)
		requireNotFound(t, err, a.ID)
		assert.Equal(t, transaction.StatusPendingInvoice, statusOf(t, store, orgA, a.ID))
	})

	t.Run("StatusMixed", func(t *testing.T) {
		err := store.UpdateStatuses(orgB.Ctx, []uuid.UUID{b.ID, a.ID}, transaction.StatusNoInvoice)
		requireNotFound(t, err, a.ID)
		assert.Equal(t, transaction.StatusPendingInvoice, statusOf(t, store, orgB, b.ID), "own row untouched too")
		assert.Equal(t, transaction.StatusPendingInvoice, statusOf(t, store, orgA, a.ID))
	})

	t.Run("DeleteMixed", func(t *testing.T) {
		err := store.DeleteTransactions(orgB.Ctx, []uuid.UUID{b.ID, a.ID})
		requireNotFound(t, err, a.ID)

		_, err = store.GetTransaction(orgB.Ctx, b.ID)
		require.NoError(t, err, "own row not deleted")
		_, err = store.GetTransaction(orgA.Ctx, a.ID)
		require.NoError(t, err)
	})

	t.Run("ListByIDs", func(t *testing.T) {
		got, err := store.ListTransactions(orgB.Ctx, transaction.ListFilter{IDs: []uuid.UUID{a.ID, b.ID}})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, b.ID, got[0].ID)
	})
}

// One missing id, here a deleted one, and the rest are left exactly as they
// were: no status written and no audit entry.
func TestTransactionStore_BulkIsAllOrNothing(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	tn := newTenant(t, "Bulk All Or Nothing")

	kept := newTransaction(t, store, tn)
	gone := newTransaction(t, store, tn)
	never := uuid.New()
	require.NoError(t, store.DeleteTransaction(tn.Ctx, gone.ID))

	auditsBefore := auditCount(t, tn.OrgID, audit.SubjectTransaction, kept.ID)

	err := store.UpdateStatuses(tn.Ctx, []uuid.UUID{kept.ID, gone.ID, never}, transaction.StatusComplete)
	requireNotFound(t, err, gone.ID, never)

	err = store.DeleteTransactions(tn.Ctx, []uuid.UUID{kept.ID, never})
	requireNotFound(t, err, never)

	assert.Equal(t, transaction.StatusPendingInvoice, statusOf(t, store, tn, kept.ID))
	assert.Equal(t, auditsBefore, auditCount(t, tn.OrgID, audit.SubjectTransaction, kept.ID))
}

// Each changed row gets the audit entry the single-row action writes, with
// the status it actually replaced.
func TestTransactionStore_BulkStatusIsAuditedPerRow(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	tn := newTenant(t, "Bulk Status Audit")

	first := newTransaction(t, store, tn)
	second := newTransaction(t, store, tn)
	require.NoError(t, store.UpdateStatus(tn.Ctx, second.ID, transaction.StatusDraft))

	before := map[uuid.UUID]int{
		first.ID:  auditCount(t, tn.OrgID, audit.SubjectTransaction, first.ID),
		second.ID: auditCount(t, tn.OrgID, audit.SubjectTransaction, second.ID),
	}

	require.NoError(t, store.UpdateStatuses(tn.Ctx, []uuid.UUID{first.ID, second.ID}, transaction.StatusComplete))

	for id, wantOld := range map[uuid.UUID]transaction.Status{
		first.ID:  transaction.StatusPendingInvoice,
		second.ID: transaction.StatusDraft,
	} {
		assert.Equal(t, transaction.StatusComplete, statusOf(t, store, tn, id))
		assert.Equal(t, before[id]+1, auditCount(t, tn.OrgID, audit.SubjectTransaction, id))

		action, actor, oldValue, newValue := lastAudit(t, tn.OrgID, audit.SubjectTransaction, id)
		assert.Equal(t, string(audit.ActionStatusChange), action)
		assert.Equal(t, tn.UserID, actor)

		var gotOld, gotNew map[string]any
		require.NoError(t, json.Unmarshal(oldValue, &gotOld))
		require.NoError(t, json.Unmarshal(newValue, &gotNew))
		assert.Equal(t, string(wantOld), gotOld["status"])
		assert.Equal(t, string(transaction.StatusComplete), gotNew["status"])
	}
}

func TestTransactionStore_BulkDeleteIsAuditedPerRow(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	tn := newTenant(t, "Bulk Delete Audit")

	ids := []uuid.UUID{newTransaction(t, store, tn).ID, newTransaction(t, store, tn).ID}
	survivor := newTransaction(t, store, tn)

	require.NoError(t, store.DeleteTransactions(tn.Ctx, ids))

	for _, id := range ids {
		_, err := store.GetTransaction(tn.Ctx, id)
		require.ErrorIs(t, err, transaction.ErrNotFound)

		action, actor, oldValue, _ := lastAudit(t, tn.OrgID, audit.SubjectTransaction, id)
		assert.Equal(t, string(audit.ActionDelete), action)
		assert.Equal(t, tn.UserID, actor)

		var gotOld map[string]any
		require.NoError(t, json.Unmarshal(oldValue, &gotOld))
		assert.Equal(t, "PA Gondomar", gotOld["description"])
	}

	list, err := store.ListTransactions(tn.Ctx, transaction.ListFilter{})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, survivor.ID, list[0].ID)
}

func TestTransactionStore_BulkBareContextFailsClosed(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	ctx := context.Background()
	ids := []uuid.UUID{uuid.New()}

	assert.ErrorIs(t, store.UpdateStatuses(ctx, ids, transaction.StatusComplete), org.ErrNoOrgContext)
	assert.ErrorIs(t, store.DeleteTransactions(ctx, ids), org.ErrNoOrgContext)
}
