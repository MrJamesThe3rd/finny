package authz_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/MrJamesThe3rd/finny/internal/authz"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

// The whole matrix, written out from the design spec's table rather than
// derived from policy.csv, so a wrong line in the policy fails here.
// Columns: owner, manager, accountant, viewer.
func TestCan_Matrix(t *testing.T) {
	t.Parallel()

	type row struct {
		perm                               authz.Permission
		owner, manager, accountant, viewer bool
	}

	rows := []row{
		{authz.Perm("transactions", "read"), true, true, true, true},
		{authz.Perm("documents", "read"), true, true, true, true},
		{authz.Perm("backends", "read"), true, true, true, true},
		{authz.Perm("export", "run"), true, true, true, true},
		{authz.Perm("members", "read"), true, true, true, true},

		{authz.Perm("transactions", "create"), true, true, true, false},
		{authz.Perm("transactions", "update"), true, true, true, false},
		{authz.StatusPerm("pending_invoice"), true, true, true, false},
		{authz.StatusPerm("complete"), true, true, true, false},
		{authz.Perm("import", "run"), true, true, true, false},
		{authz.Perm("documents", "upload"), true, true, true, false},
		{authz.Perm("audit", "read"), true, true, true, false},

		{authz.StatusPerm("draft"), true, true, false, false},
		{authz.StatusPerm("no_invoice"), true, true, false, false},
		{authz.Perm("transactions", "delete"), true, true, false, false},
		{authz.Perm("documents", "delete"), true, true, false, false},
		{authz.Perm("backends", "manage"), true, true, false, false},
		{authz.Perm("org", "rename"), true, true, false, false},
		{authz.Perm("invites", "read"), true, true, false, false},
		{authz.MemberPerm(org.RoleManager), true, true, false, false},
		{authz.MemberPerm(org.RoleAccountant), true, true, false, false},
		{authz.MemberPerm(org.RoleViewer), true, true, false, false},

		{authz.MemberPerm(org.RoleOwner), true, false, false, false},
		{authz.Perm("org", "delete"), true, false, false, false},
	}

	for _, r := range rows {
		want := map[org.Role]bool{
			org.RoleOwner:      r.owner,
			org.RoleManager:    r.manager,
			org.RoleAccountant: r.accountant,
			org.RoleViewer:     r.viewer,
		}

		for role, allowed := range want {
			assert.Equal(t, allowed, authz.Can(role, r.perm), "%s %s", role, r.perm)
		}
	}

	// Every permission the policy grants anyone is in the table above, so
	// nothing can be added to policy.csv without a row here.
	listed := map[authz.Permission]bool{}
	for _, r := range rows {
		listed[r.perm] = true
	}

	for _, p := range authz.Permissions(org.RoleOwner) {
		assert.True(t, listed[p], "policy grants %s, which the matrix does not list", p)
	}
}

func TestCan_DeniesByDefault(t *testing.T) {
	t.Parallel()

	assert.False(t, authz.Can("", authz.Perm("transactions", "read")))
	assert.False(t, authz.Can("intruder", authz.Perm("transactions", "read")))
	assert.False(t, authz.Can(org.RoleOwner, authz.Perm("transactions", "obliterate")))
	assert.False(t, authz.Can(org.RoleOwner, authz.StatusPerm("bogus")))
}

func TestPermissions_IncludeInherited(t *testing.T) {
	t.Parallel()

	got := authz.Permissions(org.RoleAccountant)

	assert.Contains(t, got, authz.Perm("transactions", "read"), "inherited from viewer")
	assert.Contains(t, got, authz.Perm("transactions", "update"))
	assert.NotContains(t, got, authz.Perm("transactions", "delete"))
	assert.Empty(t, authz.Permissions("intruder"))
}
