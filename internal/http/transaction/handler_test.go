package transaction_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	txHandler "github.com/MrJamesThe3rd/finny/internal/http/transaction"
	"github.com/MrJamesThe3rd/finny/internal/org"
	"github.com/MrJamesThe3rd/finny/internal/transaction"
)

// patch sends PATCH /{id} with body as the given role, against a repository
// holding stored. It returns the response and the transaction handed to
// UpdateTransaction, or nil when the handler never saved.
func patch(t *testing.T, role org.Role, stored transaction.Transaction, body string) (*httptest.ResponseRecorder, *transaction.Transaction) {
	t.Helper()

	repo := transaction.NewMockRepository(gomock.NewController(t))
	repo.EXPECT().GetTransaction(gomock.Any(), stored.ID).Return(&stored, nil)

	var saved *transaction.Transaction

	repo.EXPECT().UpdateTransaction(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ any, tx *transaction.Transaction) error {
			saved = tx
			return nil
		}).
		MaxTimes(1)

	r := chi.NewRouter()
	txHandler.NewHandler(transaction.NewService(repo)).Routes(r)

	req := httptest.NewRequest(http.MethodPatch, "/"+stored.ID.String(), strings.NewReader(body))
	req = req.WithContext(org.WithMembership(req.Context(), &org.Membership{
		ID: uuid.New(), UserID: uuid.New(), OrgID: uuid.New(), Role: role,
	}))

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	return rec, saved
}

func responseStatus(t *testing.T, rec *httptest.ResponseRecorder) transaction.Status {
	t.Helper()

	var resp struct {
		Status transaction.Status `json:"status"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	return resp.Status
}

// A status set by hand through PATCH /{id}/status must survive a save that
// changes nothing. The web panel's Save always sends description and
// no_invoice, so pressing it on an untouched row is exactly this request.
func TestUpdate_UnchangedSaveKeepsManualStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		giveStatus transaction.Status
		giveDoc    *uuid.UUID
		giveBody   string
	}{
		{
			name:       "CompleteWithoutDocument",
			giveStatus: transaction.StatusComplete,
			giveBody:   `{"description":"[demo] Galp Energia","no_invoice":false}`,
		},
		{
			name:       "DraftWithDescription",
			giveStatus: transaction.StatusDraft,
			giveBody:   `{"description":"[demo] Galp Energia","no_invoice":false}`,
		},
		{
			name:       "PendingInvoiceWithDocument",
			giveStatus: transaction.StatusPendingInvoice,
			giveDoc:    new(uuid.New()), // Go 1.26 new(expr)
			giveBody:   `{"description":"[demo] Galp Energia","no_invoice":false}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			stored := transaction.Transaction{
				ID:          uuid.New(),
				Amount:      4210,
				Type:        transaction.TypeExpense,
				Status:      tt.giveStatus,
				Description: "[demo] Galp Energia",
				Date:        time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
				DocumentID:  tt.giveDoc,
			}

			rec, saved := patch(t, org.RoleOwner, stored, tt.giveBody)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.NotNil(t, saved)
			assert.Equal(t, tt.giveStatus, saved.Status)
			assert.Equal(t, tt.giveStatus, responseStatus(t, rec))
		})
	}
}

// TestUpdate_StatusInference pins down when PATCH /{id} re-infers the status:
// only when an input to inference changes, and the status permission applies
// only to a status that actually changes.
func TestUpdate_StatusInference(t *testing.T) {
	t.Parallel()

	doc := uuid.New()

	tests := []struct {
		name            string
		giveRole        org.Role
		giveStatus      transaction.Status
		giveDescription string
		giveDoc         *uuid.UUID
		giveBody        string
		wantCode        int
		wantStatus      transaction.Status // checked only when wantCode is 200
	}{
		// Ticking no_invoice.
		{
			name: "TickNoInvoiceAsOwner", giveRole: org.RoleOwner,
			giveStatus: transaction.StatusComplete, giveDescription: "Fuel",
			giveBody: `{"no_invoice":true}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusNoInvoice,
		},
		{
			name: "TickNoInvoiceAsAccountantIsForbidden", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusPendingInvoice, giveDescription: "Fuel",
			giveBody: `{"no_invoice":true}`,
			wantCode: http.StatusForbidden,
		},

		// Unticking no_invoice re-infers.
		{
			name: "UntickNoInvoiceWithoutDocument", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusNoInvoice, giveDescription: "Fuel",
			giveBody: `{"no_invoice":false}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusPendingInvoice,
		},
		{
			name: "UntickNoInvoiceWithDocument", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusNoInvoice, giveDescription: "Fuel", giveDoc: &doc,
			giveBody: `{"no_invoice":false}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusComplete,
		},

		// An absent or unchanged no_invoice keeps the stored status.
		{
			name: "AbsentNoInvoiceKeepsNoInvoice", giveRole: org.RoleOwner,
			giveStatus: transaction.StatusNoInvoice, giveDescription: "Fuel",
			giveBody: `{"description":"Fuel, December"}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusNoInvoice,
		},
		{
			name: "AccountantEditsNoInvoiceRow", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusNoInvoice, giveDescription: "Fuel",
			giveBody: `{"description":"Fuel, December","no_invoice":true}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusNoInvoice,
		},

		{
			name: "ClearDescriptionKeepsNoInvoice", giveRole: org.RoleOwner,
			giveStatus: transaction.StatusNoInvoice, giveDescription: "Fuel",
			giveBody: `{"description":""}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusNoInvoice,
		},

		// Description edits re-infer only across empty and non-empty.
		{
			name: "EditTextKeepsManualComplete", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusComplete, giveDescription: "Fuel",
			giveBody: `{"description":"Fuel, December","no_invoice":false}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusComplete,
		},
		{
			name: "EditTextKeepsManualDraft", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusDraft, giveDescription: "Fuel",
			giveBody: `{"description":"Fuel, December","no_invoice":false}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusDraft,
		},
		{
			name: "FirstDescriptionWithoutDocument", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusDraft,
			giveBody:   `{"description":"Fuel","no_invoice":false}`,
			wantCode:   http.StatusOK, wantStatus: transaction.StatusPendingInvoice,
		},
		{
			name: "FirstDescriptionWithDocument", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusDraft, giveDoc: &doc,
			giveBody: `{"description":"Fuel","no_invoice":false}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusComplete,
		},
		{
			name: "ClearDescriptionAsOwner", giveRole: org.RoleOwner,
			giveStatus: transaction.StatusPendingInvoice, giveDescription: "Fuel",
			giveBody: `{"description":"","no_invoice":false}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusDraft,
		},
		{
			name: "ClearDescriptionAsAccountantIsForbidden", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusPendingInvoice, giveDescription: "Fuel",
			giveBody: `{"description":"","no_invoice":false}`,
			wantCode: http.StatusForbidden,
		},

		// Fields that do not drive inference leave the status alone.
		{
			name: "AmountEditKeepsStatus", giveRole: org.RoleAccountant,
			giveStatus: transaction.StatusComplete, giveDescription: "Fuel",
			giveBody: `{"amount":5000}`,
			wantCode: http.StatusOK, wantStatus: transaction.StatusComplete,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			stored := transaction.Transaction{
				ID:          uuid.New(),
				Amount:      4210,
				Type:        transaction.TypeExpense,
				Status:      tt.giveStatus,
				Description: tt.giveDescription,
				Date:        time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
				DocumentID:  tt.giveDoc,
			}

			rec, saved := patch(t, tt.giveRole, stored, tt.giveBody)

			require.Equal(t, tt.wantCode, rec.Code, rec.Body.String())

			if tt.wantCode != http.StatusOK {
				assert.Nil(t, saved, "a refused request must not save")
				return
			}

			require.NotNil(t, saved)
			assert.Equal(t, tt.wantStatus, saved.Status)
			assert.Equal(t, tt.wantStatus, responseStatus(t, rec))
		})
	}
}
