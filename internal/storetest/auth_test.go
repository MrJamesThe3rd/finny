package storetest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/MrJamesThe3rd/finny/internal/auth"
	authstore "github.com/MrJamesThe3rd/finny/internal/auth/store"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit/sqlcdb"
)

func newAccount(suffix string) *auth.User {
	now := time.Now()

	return &auth.User{
		ID:        uuid.New(),
		Email:     "Case.Probe-" + suffix + "@Finny.test",
		Username:  "Case.Probe-" + suffix,
		Name:      "Case Probe",
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// asAdmin is the context of an instance admin's request. User writes record
// who made them, so they need one.
func asAdmin() context.Context {
	return auth.WithUserID(context.Background(), uuid.New())
}

func TestAuthStore_LoginIgnoresCase(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := authstore.New(testDB)
	u := newAccount(uuid.NewString()[:8])
	require.NoError(t, store.CreateUser(asAdmin(), u))

	for _, login := range []string{u.Email, strings.ToLower(u.Email), strings.ToUpper(u.Username), u.Username} {
		got, err := store.GetUserByLogin(context.Background(), login)
		require.NoError(t, err, login)
		assert.Equal(t, u.ID, got.ID, login)
	}
}

func TestAuthStore_RefusesAccountsThatDifferOnlyInCase(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := authstore.New(testDB)
	suffix := uuid.NewString()[:8]
	require.NoError(t, store.CreateUser(asAdmin(), newAccount(suffix)))

	sameEmail := newAccount(suffix)
	sameEmail.Email = strings.ToUpper(sameEmail.Email)
	sameEmail.Username = "other-" + suffix
	assert.ErrorIs(t, store.CreateUser(asAdmin(), sameEmail), auth.ErrUserExists)

	sameUsername := newAccount(suffix)
	sameUsername.Email = "other-" + suffix + "@finny.test"
	sameUsername.Username = strings.ToLower(sameUsername.Username)
	assert.ErrorIs(t, store.CreateUser(asAdmin(), sameUsername), auth.ErrUserExists)
}

// The service refuses '@' first; the CHECK is the backstop for anything that
// writes users directly.
func TestAuthStore_UsernameCannotContainAt(t *testing.T) {
	t.Parallel()
	requireDB(t)

	u := newAccount(uuid.NewString()[:8])
	u.Username = "has@at-" + uuid.NewString()[:8]

	err := authstore.New(testDB).CreateUser(asAdmin(), u)
	require.Error(t, err)
	assert.NotErrorIs(t, err, auth.ErrUserExists)
}

func TestAuthStore_UserWritesAreInTheInstanceAudit(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := authstore.New(testDB)
	adminID := uuid.New()
	ctx := auth.WithUserID(context.Background(), adminID)
	u := newAccount(uuid.NewString()[:8])

	require.NoError(t, store.CreateUser(ctx, u))
	require.NoError(t, store.DeleteUser(ctx, u.ID))

	rows, err := sqlcdb.New(testDB).ListForSubject(ctx, sqlcdb.ListForSubjectParams{
		SubjectType: instanceaudit.SubjectUser, SubjectID: u.ID,
	})
	require.NoError(t, err)
	require.Len(t, rows, 2)

	actions := []string{rows[0].Action, rows[1].Action}
	assert.ElementsMatch(t, []string{string(instanceaudit.ActionCreateUser), string(instanceaudit.ActionDeleteUser)}, actions)

	for _, r := range rows {
		assert.Equal(t, adminID, r.ActorUserID)
		assert.Contains(t, string(r.Detail), u.Email)
		assert.NotContains(t, string(r.Detail), "password")
	}
}

// Without an actor the record would claim nobody did it, so nothing is
// written at all.
func TestAuthStore_CreateUserWithoutAnActorWritesNothing(t *testing.T) {
	t.Parallel()
	requireDB(t)

	u := newAccount(uuid.NewString()[:8])

	err := authstore.New(testDB).CreateUser(context.Background(), u)
	require.ErrorIs(t, err, instanceaudit.ErrNoActor)

	_, err = authstore.New(testDB).GetUserByID(context.Background(), u.ID)
	assert.ErrorIs(t, err, auth.ErrUserNotFound, "the insert rolled back with the audit row")
}
