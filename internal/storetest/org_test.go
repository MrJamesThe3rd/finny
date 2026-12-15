package storetest

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/MrJamesThe3rd/finny/internal/audit"
	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit/sqlcdb"
	"github.com/MrJamesThe3rd/finny/internal/org"
	orgstore "github.com/MrJamesThe3rd/finny/internal/org/store"
)

func TestOrgStore_ListForUser(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)

	orgA := newTenant(t, "Practice Client One")
	orgB := newTenant(t, "Practice Client Two")

	got, err := store.ListForUser(context.Background(), orgA.UserID)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, orgA.OrgID, got[0].ID)
	assert.Equal(t, org.RoleOwner, got[0].Role)

	// An accountant holds memberships in several organizations.
	accountant := insertUser(t)
	require.NoError(t, store.AddMember(orgA.Ctx, &org.Membership{
		UserID: accountant, OrgID: orgA.OrgID, Role: org.RoleAccountant,
	}))
	require.NoError(t, store.AddMember(orgB.Ctx, &org.Membership{
		UserID: accountant, OrgID: orgB.OrgID, Role: org.RoleAccountant,
	}))

	got, err = store.ListForUser(context.Background(), accountant)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, org.RoleAccountant, got[0].Role)
}

func TestOrgStore_GetMembership(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Membership Lookup")
	ctx := context.Background()

	t.Run("Member", func(t *testing.T) {
		got, err := store.GetMembership(ctx, tn.UserID, tn.OrgID)
		require.NoError(t, err)
		assert.Equal(t, org.RoleOwner, got.Role)
	})

	t.Run("StrangerGetsTheSameAnswerAsAMissingOrg", func(t *testing.T) {
		stranger := insertUser(t)

		_, err := store.GetMembership(ctx, stranger, tn.OrgID)
		assert.ErrorIs(t, err, org.ErrNotFound)

		_, err = store.GetMembership(ctx, tn.UserID, uuid.New())
		assert.ErrorIs(t, err, org.ErrNotFound)
	})

	t.Run("RevokedIsNotAMember", func(t *testing.T) {
		accountant := insertUser(t)
		require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{
			UserID: accountant, OrgID: tn.OrgID, Role: org.RoleAccountant,
		}))

		_, err := store.GetMembership(ctx, accountant, tn.OrgID)
		require.NoError(t, err)

		require.NoError(t, store.RevokeMember(tn.Ctx, tn.OrgID, accountant, allowAll))

		_, err = store.GetMembership(ctx, accountant, tn.OrgID)
		assert.ErrorIs(t, err, org.ErrNotFound, "a revoked member is refused on the next request")

		// Append-only: the row survives with revoked_at set, because it is the
		// record that someone had access during a period they signed off.
		var revoked bool
		require.NoError(t, testDB.QueryRowContext(ctx, `
			SELECT revoked_at IS NOT NULL FROM memberships WHERE org_id = $1 AND user_id = $2
		`, tn.OrgID, accountant).Scan(&revoked))
		assert.True(t, revoked)
	})
}

func allowAll(org.Role) bool { return true }

// An organization that loses its last owner has no one left who can manage
// owners or delete it, so the store refuses.
func TestOrgStore_RevokeMember_LastOwner(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Last Owner")

	err := store.RevokeMember(tn.Ctx, tn.OrgID, tn.UserID, allowAll)
	assert.ErrorIs(t, err, org.ErrLastOwner)

	// With a second owner it is allowed, and the org keeps one.
	second := insertUser(t)
	require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{
		UserID: second, OrgID: tn.OrgID, Role: org.RoleOwner,
	}))

	require.NoError(t, store.RevokeMember(tn.Ctx, tn.OrgID, tn.UserID, allowAll))

	_, err = store.GetMembership(context.Background(), second, tn.OrgID)
	require.NoError(t, err)

	// And now the survivor is the last owner.
	assert.ErrorIs(t, store.RevokeMember(tn.Ctx, tn.OrgID, second, allowAll), org.ErrLastOwner)
}

func TestOrgStore_RevokeMember_NotAMember(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Revoke Stranger")

	err := store.RevokeMember(tn.Ctx, tn.OrgID, insertUser(t), allowAll)
	assert.ErrorIs(t, err, org.ErrNotFound)
}

// Re-granting a revoked membership reactivates the one row: memberships is
// UNIQUE (user_id, org_id), so a second row cannot exist.
func TestOrgStore_AddMember_ReactivatesRevoked(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Reactivate")
	accountant := insertUser(t)

	require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{
		UserID: accountant, OrgID: tn.OrgID, Role: org.RoleAccountant,
	}))
	require.NoError(t, store.RevokeMember(tn.Ctx, tn.OrgID, accountant, allowAll))
	require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{
		UserID: accountant, OrgID: tn.OrgID, Role: org.RoleAccountant,
	}))

	got, err := store.GetMembership(context.Background(), accountant, tn.OrgID)
	require.NoError(t, err)
	assert.Equal(t, org.RoleAccountant, got.Role)

	var rows int
	require.NoError(t, testDB.QueryRowContext(context.Background(), `
		SELECT count(*) FROM memberships WHERE org_id = $1 AND user_id = $2
	`, tn.OrgID, accountant).Scan(&rows))
	assert.Equal(t, 1, rows)
}

// Adding someone who is already an active member must not change their role.
// The old upsert did, and it skipped the last-owner check: re-adding an org's
// only owner as accountant left the organization with no owner.
func TestOrgStore_AddMember_RefusesActiveMember(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Re-add Active")

	err := store.AddMember(tn.Ctx, &org.Membership{
		UserID: tn.UserID, OrgID: tn.OrgID, Role: org.RoleAccountant,
	})
	assert.ErrorIs(t, err, org.ErrMemberExists)

	got, err := store.GetMembership(context.Background(), tn.UserID, tn.OrgID)
	require.NoError(t, err)
	assert.Equal(t, org.RoleOwner, got.Role, "the sole owner keeps their role")
	assert.Equal(t, 1, auditCount(t, tn.OrgID, audit.SubjectMembership, tn.UserID),
		"a refused add writes no audit row")
}

// An organization with no owner is unreachable, so both rows commit together.
func TestOrgStore_CreateWithOwnerIsAudited(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	userID := insertUser(t)
	ctx := auth.WithUserID(context.Background(), userID)

	o := &org.Organization{Name: "Audited Org", NIF: "517948974"}
	require.NoError(t, store.CreateWithOwner(ctx, o, userID))

	assert.Equal(t, 1, auditCount(t, o.ID, audit.SubjectOrganization, o.ID))
	assert.Equal(t, 1, auditCount(t, o.ID, audit.SubjectMembership, userID))

	action, actor, _, _ := lastAudit(t, o.ID, audit.SubjectMembership, userID)
	assert.Equal(t, string(audit.ActionGrant), action)
	assert.Equal(t, userID, actor)
}

func TestOrgStore_MembershipGrantAndRevokeAreAudited(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Member Audit")
	accountant := insertUser(t)

	require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{
		UserID: accountant, OrgID: tn.OrgID, Role: org.RoleAccountant,
	}))
	require.NoError(t, store.RevokeMember(tn.Ctx, tn.OrgID, accountant, allowAll))

	assert.Equal(t, 2, auditCount(t, tn.OrgID, audit.SubjectMembership, accountant))

	action, actor, oldValue, _ := lastAudit(t, tn.OrgID, audit.SubjectMembership, accountant)
	assert.Equal(t, string(audit.ActionRevoke), action)
	assert.Equal(t, tn.UserID, actor, "the actor is the owner who revoked, not the member")
	assert.Contains(t, string(oldValue), string(org.RoleAccountant))
}

func TestOrgStore_ListMembers(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Member List")
	viewer, gone := insertUser(t), insertUser(t)

	for _, id := range []uuid.UUID{viewer, gone} {
		require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{UserID: id, OrgID: tn.OrgID, Role: org.RoleViewer}))
	}

	require.NoError(t, store.RevokeMember(tn.Ctx, tn.OrgID, gone, allowAll))

	got, err := store.ListMembers(tn.Ctx, tn.OrgID)
	require.NoError(t, err)
	require.Len(t, got, 2, "revoked members are not listed")
	assert.Equal(t, tn.UserID, got[0].UserID, "oldest first")
	assert.Equal(t, org.RoleOwner, got[0].Role)
	assert.Equal(t, viewer, got[1].UserID)
	assert.Equal(t, org.RoleViewer, got[1].Role)
	assert.NotEmpty(t, got[1].Email)
}

// The two new roles pass the widened CHECK constraint.
func TestOrgStore_AcceptsEveryRole(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Every Role")

	for _, role := range []org.Role{org.RoleOwner, org.RoleManager, org.RoleAccountant, org.RoleViewer} {
		require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{UserID: insertUser(t), OrgID: tn.OrgID, Role: role}), role)
	}

	_, err := testDB.ExecContext(tn.Ctx,
		`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'superuser')`, insertUser(t), tn.OrgID)
	assert.Error(t, err, "the CHECK constraint still refuses unknown roles")
}

func TestOrgStore_ChangeRole(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)

	roleOf := func(t *testing.T, tn tenant, userID uuid.UUID) org.Role {
		t.Helper()

		m, err := store.GetMembership(context.Background(), userID, tn.OrgID)
		require.NoError(t, err)

		return m.Role
	}

	t.Run("ChangesAndAudits", func(t *testing.T) {
		tn := newTenant(t, "Role Change")
		member := insertUser(t)
		require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{UserID: member, OrgID: tn.OrgID, Role: org.RoleViewer}))

		require.NoError(t, store.ChangeRole(tn.Ctx, tn.OrgID, member, org.RoleManager, allowAll))
		assert.Equal(t, org.RoleManager, roleOf(t, tn, member))

		action, actor, oldValue, newValue := lastAudit(t, tn.OrgID, audit.SubjectMembership, member)
		assert.Equal(t, string(audit.ActionUpdate), action)
		assert.Equal(t, tn.UserID, actor)
		assert.Contains(t, string(oldValue), string(org.RoleViewer))
		assert.Contains(t, string(newValue), string(org.RoleManager))
	})

	t.Run("SameRoleIsANoOp", func(t *testing.T) {
		tn := newTenant(t, "Role Unchanged")
		before := auditCount(t, tn.OrgID, audit.SubjectMembership, tn.UserID)

		require.NoError(t, store.ChangeRole(tn.Ctx, tn.OrgID, tn.UserID, org.RoleOwner, allowAll))
		assert.Equal(t, before, auditCount(t, tn.OrgID, audit.SubjectMembership, tn.UserID), "nothing changed, nothing audited")
	})

	t.Run("LastOwnerCannotBeDemoted", func(t *testing.T) {
		tn := newTenant(t, "Last Owner Demotion")

		err := store.ChangeRole(tn.Ctx, tn.OrgID, tn.UserID, org.RoleManager, allowAll)
		assert.ErrorIs(t, err, org.ErrLastOwner)
		assert.Equal(t, org.RoleOwner, roleOf(t, tn, tn.UserID))

		// Ownership moves by promoting someone first, then stepping down.
		heir := insertUser(t)
		require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{UserID: heir, OrgID: tn.OrgID, Role: org.RoleManager}))
		require.NoError(t, store.ChangeRole(tn.Ctx, tn.OrgID, heir, org.RoleOwner, allowAll))
		require.NoError(t, store.ChangeRole(tn.Ctx, tn.OrgID, tn.UserID, org.RoleManager, allowAll))
		assert.Equal(t, org.RoleManager, roleOf(t, tn, tn.UserID))
	})

	// may is asked about the role the member holds under the lock, so a
	// manager cannot touch an owner.
	t.Run("RefusedForTheMembersCurrentRole", func(t *testing.T) {
		tn := newTenant(t, "Role Change Refused")
		second := insertUser(t)
		require.NoError(t, store.AddMember(tn.Ctx, &org.Membership{UserID: second, OrgID: tn.OrgID, Role: org.RoleOwner}))

		notOwners := func(r org.Role) bool { return r != org.RoleOwner }

		assert.ErrorIs(t, store.ChangeRole(tn.Ctx, tn.OrgID, second, org.RoleViewer, notOwners), org.ErrRoleForbidden)
		assert.ErrorIs(t, store.RevokeMember(tn.Ctx, tn.OrgID, second, notOwners), org.ErrRoleForbidden)
		assert.Equal(t, org.RoleOwner, roleOf(t, tn, second))
	})

	t.Run("NotAMember", func(t *testing.T) {
		tn := newTenant(t, "Role Change Stranger")

		err := store.ChangeRole(tn.Ctx, tn.OrgID, insertUser(t), org.RoleViewer, allowAll)
		assert.ErrorIs(t, err, org.ErrNotFound)
	})
}

func TestOrgStore_Update(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Before Rename")
	name, nif := "After Rename", "123456789"

	got, err := store.Update(tn.Ctx, tn.OrgID, org.UpdateOrgParams{Name: &name, NIF: &nif})
	require.NoError(t, err)
	assert.Equal(t, name, got.Name)
	assert.Equal(t, nif, got.NIF)

	action, actor, oldValue, newValue := lastAudit(t, tn.OrgID, audit.SubjectOrganization, tn.OrgID)
	assert.Equal(t, string(audit.ActionUpdate), action)
	assert.Equal(t, tn.UserID, actor)
	assert.Contains(t, string(oldValue), "Before Rename")
	assert.Contains(t, string(newValue), "After Rename")

	// Only the NIF, then cleared; the name stays.
	empty := ""
	got, err = store.Update(tn.Ctx, tn.OrgID, org.UpdateOrgParams{NIF: &empty})
	require.NoError(t, err)
	assert.Equal(t, name, got.Name)
	assert.Empty(t, got.NIF)

	// Nothing changed, nothing audited.
	before := auditCount(t, tn.OrgID, audit.SubjectOrganization, tn.OrgID)
	_, err = store.Update(tn.Ctx, tn.OrgID, org.UpdateOrgParams{Name: &name})
	require.NoError(t, err)
	assert.Equal(t, before, auditCount(t, tn.OrgID, audit.SubjectOrganization, tn.OrgID))
}

func TestOrgStore_DeleteAndRestore(t *testing.T) {
	t.Parallel()
	requireDB(t)

	store := orgstore.New(testDB)
	tn := newTenant(t, "Soft Deleted")
	ctx := context.Background()

	require.NoError(t, store.Delete(tn.Ctx, tn.OrgID))

	// Gone for its members: not listed, and the membership lookup behind
	// RequireOrg refuses it the same way as an organization that never was.
	listed, err := store.ListForUser(ctx, tn.UserID)
	require.NoError(t, err)
	assert.Empty(t, listed)

	_, err = store.GetMembership(ctx, tn.UserID, tn.OrgID)
	require.ErrorIs(t, err, org.ErrNotFound)

	assert.ErrorIs(t, store.Delete(tn.Ctx, tn.OrgID), org.ErrNotFound, "deleting twice")

	deleted, err := store.ListDeleted(ctx)
	require.NoError(t, err)
	assert.True(t, containsOrg(deleted, tn.OrgID), "the admin sees it")

	// Nothing was purged: the books are still there.
	var memberships int
	require.NoError(t, testDB.QueryRowContext(ctx,
		`SELECT count(*) FROM memberships WHERE org_id = $1`, tn.OrgID).Scan(&memberships))
	assert.Equal(t, 1, memberships)

	require.NoError(t, store.Restore(tn.Ctx, tn.OrgID))

	_, err = store.GetMembership(ctx, tn.UserID, tn.OrgID)
	require.NoError(t, err, "members are back in")

	action, _, _, _ := lastAudit(t, tn.OrgID, audit.SubjectOrganization, tn.OrgID)
	assert.Equal(t, string(audit.ActionRestore), action)

	instance, err := sqlcdb.New(testDB).ListForSubject(ctx, sqlcdb.ListForSubjectParams{
		SubjectType: instanceaudit.SubjectOrganization, SubjectID: tn.OrgID,
	})
	require.NoError(t, err)
	require.Len(t, instance, 1)
	assert.Equal(t, string(instanceaudit.ActionRestoreOrg), instance[0].Action)
	assert.Equal(t, tn.UserID, instance[0].ActorUserID)

	assert.ErrorIs(t, store.Restore(tn.Ctx, tn.OrgID), org.ErrNotDeleted)
	assert.ErrorIs(t, store.Restore(tn.Ctx, uuid.New()), org.ErrNotFound)
}

func containsOrg(orgs []*org.Organization, id uuid.UUID) bool {
	for _, o := range orgs {
		if o.ID == id {
			return true
		}
	}

	return false
}
