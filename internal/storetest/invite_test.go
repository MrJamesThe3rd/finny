package storetest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/MrJamesThe3rd/finny/internal/audit"
	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/invite"
	invitestore "github.com/MrJamesThe3rd/finny/internal/invite/store"
	"github.com/MrJamesThe3rd/finny/internal/org"
	orgstore "github.com/MrJamesThe3rd/finny/internal/org/store"
)

// newInvite stores an invite for email into tn's organization and returns
// its token hash.
func newInvite(t *testing.T, tn tenant, email string, role org.Role, expiresIn time.Duration) string {
	t.Helper()

	hash := auth.HashToken(uuid.NewString())
	inv := &invite.Invite{
		OrgID: tn.OrgID, Email: email, Role: role, InvitedBy: tn.UserID,
		ExpiresAt: time.Now().Add(expiresIn),
	}
	require.NoError(t, invitestore.New(testDB).Create(tn.Ctx, inv, hash))

	return hash
}

func userByID(t *testing.T, id uuid.UUID) *auth.User {
	t.Helper()

	var u auth.User
	require.NoError(t, testDB.QueryRowContext(context.Background(),
		`SELECT id, email FROM users WHERE id = $1`, id).Scan(&u.ID, &u.Email))

	return &u
}

func TestInviteStore_CreateAndList(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := invitestore.New(testDB)
	tn := newTenant(t, "Invites Listed")
	email := "new-" + uuid.NewString()[:8] + "@finny.test"

	first := newInvite(t, tn, email, org.RoleViewer, invite.Lifetime)

	// Inviting again, in other case, replaces the first: its link stops
	// working and only one invite is listed.
	second := newInvite(t, tn, strings.ToUpper(email), org.RoleAccountant, invite.Lifetime)

	_, err := store.Preview(context.Background(), first)
	require.ErrorIs(t, err, invite.ErrInvalid)

	p, err := store.Preview(context.Background(), second)
	require.NoError(t, err)
	assert.Equal(t, org.RoleAccountant, p.Role)
	assert.Equal(t, "Invites Listed", p.OrgName)
	assert.False(t, p.AccountExists)

	listed, err := store.ListUsable(tn.Ctx, tn.OrgID)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, org.RoleAccountant, listed[0].Role)

	// Expired invites are not listed.
	newInvite(t, tn, "expired-"+email, org.RoleViewer, -time.Minute)

	listed, err = store.ListUsable(tn.Ctx, tn.OrgID)
	require.NoError(t, err)
	assert.Len(t, listed, 1)
}

func TestInviteStore_RefusesActiveMember(t *testing.T) {
	t.Parallel()
	requireDB(t)

	tn := newTenant(t, "Invite Member")
	owner := userByID(t, tn.UserID)

	err := invitestore.New(testDB).Create(tn.Ctx, &invite.Invite{
		OrgID: tn.OrgID, Email: strings.ToUpper(owner.Email), Role: org.RoleViewer,
		InvitedBy: tn.UserID, ExpiresAt: time.Now().Add(time.Hour),
	}, auth.HashToken(uuid.NewString()))
	assert.ErrorIs(t, err, invite.ErrAlreadyMember)
}

func TestInviteStore_AcceptExistingAccount(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := invitestore.New(testDB)
	tn := newTenant(t, "Invite Accept")
	joiner := userByID(t, insertUser(t))
	stranger := userByID(t, insertUser(t))

	hash := newInvite(t, tn, strings.ToUpper(joiner.Email), org.RoleManager, invite.Lifetime)

	p, err := store.Preview(context.Background(), hash)
	require.NoError(t, err)
	assert.True(t, p.AccountExists, "the joiner signs in rather than signing up")

	// Someone else's account cannot use the link, and trying does not use it up.
	require.ErrorIs(t, store.Accept(context.Background(), hash, stranger), invite.ErrInvalid)

	require.NoError(t, store.Accept(context.Background(), hash, joiner))

	m, err := orgstore.New(testDB).GetMembership(context.Background(), joiner.ID, tn.OrgID)
	require.NoError(t, err)
	assert.Equal(t, org.RoleManager, m.Role)

	action, actor, _, newValue := lastAudit(t, tn.OrgID, audit.SubjectMembership, joiner.ID)
	assert.Equal(t, string(audit.ActionGrant), action)
	assert.Equal(t, joiner.ID, actor)
	assert.Contains(t, string(newValue), tn.UserID.String(), "who invited them")

	assert.ErrorIs(t, store.Accept(context.Background(), hash, joiner), invite.ErrInvalid, "used once")
}

func TestInviteStore_AcceptNewAccount(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := invitestore.New(testDB)
	tn := newTenant(t, "Invite Sign-up")
	suffix := uuid.NewString()[:8]
	hash := newInvite(t, tn, "Signup-"+suffix+"@finny.test", org.RoleViewer, invite.Lifetime)

	taken := userByID(t, insertUser(t))
	var takenName string
	require.NoError(t, testDB.QueryRowContext(context.Background(),
		`SELECT username FROM users WHERE id = $1`, taken.ID).Scan(&takenName))

	// A taken username, in other case, is the person's to fix: the invite
	// stays usable.
	err := store.AcceptNewUser(context.Background(), hash, &auth.User{
		ID: uuid.New(), Username: strings.ToUpper(takenName), PasswordHash: "x",
	})
	require.ErrorIs(t, err, auth.ErrUserExists)

	user := &auth.User{ID: uuid.New(), Username: "signup-" + suffix, Name: "New Person", PasswordHash: "x"}
	require.NoError(t, store.AcceptNewUser(context.Background(), hash, user))
	assert.Equal(t, "Signup-"+suffix+"@finny.test", user.Email, "the account gets the invite's email")

	m, err := orgstore.New(testDB).GetMembership(context.Background(), user.ID, tn.OrgID)
	require.NoError(t, err)
	assert.Equal(t, org.RoleViewer, m.Role)

	// An invite for an email that already has an account cannot make a
	// second one.
	other := newTenant(t, "Invite Sign-up Again")
	again := newInvite(t, other, strings.ToLower(user.Email), org.RoleViewer, invite.Lifetime)
	err = store.AcceptNewUser(context.Background(), again, &auth.User{
		ID: uuid.New(), Username: "second-" + suffix, PasswordHash: "x",
	})
	assert.ErrorIs(t, err, invite.ErrInvalid)
}

func TestInviteStore_UnusableInvites(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := invitestore.New(testDB)
	ctx := context.Background()

	t.Run("Expired", func(t *testing.T) {
		tn := newTenant(t, "Invite Expired")
		joiner := userByID(t, insertUser(t))
		hash := newInvite(t, tn, joiner.Email, org.RoleViewer, -time.Minute)

		_, err := store.Preview(ctx, hash)
		require.ErrorIs(t, err, invite.ErrInvalid)
		assert.ErrorIs(t, store.Accept(ctx, hash, joiner), invite.ErrInvalid)
	})

	t.Run("OrganizationDeleted", func(t *testing.T) {
		tn := newTenant(t, "Invite Deleted Org")
		joiner := userByID(t, insertUser(t))
		hash := newInvite(t, tn, joiner.Email, org.RoleViewer, invite.Lifetime)
		require.NoError(t, orgstore.New(testDB).Delete(tn.Ctx, tn.OrgID))

		assert.ErrorIs(t, store.Accept(ctx, hash, joiner), invite.ErrInvalid)
	})

	t.Run("UnknownToken", func(t *testing.T) {
		_, err := store.Preview(ctx, auth.HashToken("not-a-token"))
		assert.ErrorIs(t, err, invite.ErrInvalid)
	})
}

func TestInviteStore_Cancel(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := invitestore.New(testDB)
	tn := newTenant(t, "Invite Cancel")
	hash := newInvite(t, tn, "cancel-"+uuid.NewString()[:8]+"@finny.test", org.RoleOwner, invite.Lifetime)

	listed, err := store.ListUsable(tn.Ctx, tn.OrgID)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	id := listed[0].ID

	notOwners := func(r org.Role) bool { return r != org.RoleOwner }
	require.ErrorIs(t, store.Cancel(tn.Ctx, tn.OrgID, id, notOwners), org.ErrRoleForbidden)
	require.ErrorIs(t, store.Cancel(tn.Ctx, uuid.New(), id, allowAll), invite.ErrNotFound, "another organization's invite")

	require.NoError(t, store.Cancel(tn.Ctx, tn.OrgID, id, allowAll))

	_, err = store.Preview(context.Background(), hash)
	assert.ErrorIs(t, err, invite.ErrInvalid)
	assert.ErrorIs(t, store.Cancel(tn.Ctx, tn.OrgID, id, allowAll), invite.ErrNotFound, "cancelling twice")
}
