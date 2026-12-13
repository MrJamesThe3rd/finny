package storetest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/MrJamesThe3rd/finny/internal/transaction"
	txstore "github.com/MrJamesThe3rd/finny/internal/transaction/store"
)

// listFixture is a small, deliberately awkward ledger: mixed amount signs,
// accented and unaccented spellings, a LIKE wildcard in a description, and
// two rows that tie on date.
func listFixture(t *testing.T, store *txstore.Store, tn tenant) {
	t.Helper()

	day := func(d int) time.Time { return time.Date(2026, 3, d, 0, 0, 0, 0, time.UTC) }

	rows := []transaction.Transaction{
		{Amount: -4999, Type: transaction.TypeExpense, Description: "Continente", RawDescription: "COMPRA CONTINENTE", Date: day(1)},
		{Amount: 1250, Type: transaction.TypeExpense, Description: "Café Central", RawDescription: "CAFE CENTRAL", Date: day(5)},
		{Amount: 210000, Type: transaction.TypeIncome, Description: "Salary", RawDescription: "TRF SALARIO", Date: day(10)},
		{Amount: -8900, Type: transaction.TypeExpense, Description: "NOS", RawDescription: "FATURA NOS 100% FIBRA", Date: day(10)},
		// Later in the day than midnight: an end_date of the 20th must still
		// include it once the handler widens the bound to the whole day.
		{Amount: -6500, Type: transaction.TypeExpense, Description: "Galp", RawDescription: "GALP", Date: day(20).Add(15 * time.Hour)},
	}

	for i := range rows {
		rows[i].Status = transaction.StatusPendingInvoice
		require.NoError(t, store.CreateTransaction(tn.Ctx, &rows[i]))
	}
}

func descriptions(txs []*transaction.Transaction) []string {
	out := make([]string, len(txs))
	for i, tx := range txs {
		out[i] = tx.Description
	}

	return out
}

func TestTransactionStore_ListSortsAndPages(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	tn := newTenant(t, "List Sort")
	listFixture(t, store, tn)

	list := func(f transaction.ListFilter) []string {
		t.Helper()

		got, err := store.ListTransactions(tn.Ctx, f)
		require.NoError(t, err)

		return descriptions(got)
	}

	t.Run("ZeroValueIsOldestFirstAndUnpaged", func(t *testing.T) {
		got := list(transaction.ListFilter{})
		require.Len(t, got, 5)
		assert.Equal(t, "Continente", got[0])
		assert.Equal(t, "Galp", got[4])
	})

	t.Run("Newest", func(t *testing.T) {
		got := list(transaction.ListFilter{Sort: transaction.SortNewest})
		assert.Equal(t, "Galp", got[0])
		assert.Equal(t, "Continente", got[4])
	})

	t.Run("LargestUsesMagnitudeWhateverTheSign", func(t *testing.T) {
		got := list(transaction.ListFilter{Sort: transaction.SortLargest})
		assert.Equal(t, []string{"Salary", "NOS", "Galp", "Continente", "Café Central"}, got)
	})

	t.Run("Smallest", func(t *testing.T) {
		got := list(transaction.ListFilter{Sort: transaction.SortSmallest})
		assert.Equal(t, "Café Central", got[0])
	})

	t.Run("PagesCoverEveryRowOnce", func(t *testing.T) {
		// Salary and NOS tie on date, so this also checks the tie-breaker.
		var seen []string
		for offset := 0; offset < 5; offset += 2 {
			seen = append(seen, list(transaction.ListFilter{Sort: transaction.SortNewest, Limit: 2, Offset: offset})...)
		}

		assert.ElementsMatch(t, list(transaction.ListFilter{}), seen)
		assert.Len(t, seen, 5)
	})

	t.Run("OffsetPastTheEndIsEmpty", func(t *testing.T) {
		assert.Empty(t, list(transaction.ListFilter{Limit: 2, Offset: 10}))
	})
}

func TestTransactionStore_ListSearch(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	tn := newTenant(t, "List Search")
	listFixture(t, store, tn)

	search := func(q string) []string {
		t.Helper()

		got, err := store.ListTransactions(tn.Ctx, transaction.ListFilter{Query: q})
		require.NoError(t, err)

		return descriptions(got)
	}

	assert.Equal(t, []string{"Café Central"}, search("cafe"), "accents are ignored")
	assert.Equal(t, []string{"Café Central"}, search("CAFÉ"), "case is ignored")
	assert.Equal(t, []string{"Salary"}, search("salario"), "raw description is searched")
	assert.Equal(t, []string{"NOS"}, search("nos fatura"), "terms match in any order")
	assert.Empty(t, search("nos continente"), "every term must match")
	assert.Equal(t, []string{"NOS"}, search("100%"), "% is literal, not a wildcard")
	assert.Empty(t, search("_"), "_ is literal, not a wildcard")
}

func TestTransactionStore_Summarize(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := txstore.New(testDB)
	tn := newTenant(t, "Summarize")
	listFixture(t, store, tn)

	t.Run("CoversEveryMatchIgnoringThePage", func(t *testing.T) {
		got, err := store.SummarizeTransactions(tn.Ctx, transaction.ListFilter{Limit: 1, Offset: 3})
		require.NoError(t, err)
		assert.Equal(t, transaction.Summary{Count: 5, Income: 210000, Expense: 4999 + 1250 + 8900 + 6500}, got)
	})

	t.Run("AppliesTheSameFilters", func(t *testing.T) {
		start := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)

		got, err := store.SummarizeTransactions(tn.Ctx, transaction.ListFilter{StartDate: &start})
		require.NoError(t, err)
		assert.Equal(t, transaction.Summary{Count: 3, Income: 210000, Expense: 8900 + 6500}, got)

		got, err = store.SummarizeTransactions(tn.Ctx, transaction.ListFilter{StartDate: &start, Query: "fatura"})
		require.NoError(t, err)
		assert.Equal(t, transaction.Summary{Count: 1, Expense: 8900}, got)
	})

	t.Run("EmptyIsZeroNotNull", func(t *testing.T) {
		got, err := store.SummarizeTransactions(tn.Ctx, transaction.ListFilter{Query: "nothing-matches"})
		require.NoError(t, err)
		assert.Equal(t, transaction.Summary{}, got)
	})
}
