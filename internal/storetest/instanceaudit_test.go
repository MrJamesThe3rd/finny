package storetest

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/MrJamesThe3rd/finny/internal/instanceaudit"
)

// Tests share the database and run in parallel, so each filters on an actor
// of its own.
func TestInstanceAuditLog_List(t *testing.T) {
	t.Parallel()
	requireDB(t)

	ctx := context.Background()
	actor := insertUser(t)
	userA, userB, orgC := uuid.New(), uuid.New(), uuid.New()

	for _, e := range []instanceaudit.Entry{
		{ActorUserID: actor, Action: instanceaudit.ActionCreateUser, SubjectType: instanceaudit.SubjectUser, SubjectID: userA},
		{ActorUserID: actor, Action: instanceaudit.ActionRestoreOrg, SubjectType: instanceaudit.SubjectOrganization, SubjectID: orgC},
		{
			ActorUserID: actor, Action: instanceaudit.ActionDeleteUser, SubjectType: instanceaudit.SubjectUser, SubjectID: userB,
			Detail: map[string]any{"email": "b@finny.test"},
		},
	} {
		require.NoError(t, instanceaudit.Record(ctx, testDB, e))
	}

	log := instanceaudit.NewLog(testDB)

	all, err := log.List(ctx, instanceaudit.Filter{ActorUserID: actor, Limit: 50})
	require.NoError(t, err)
	assert.Equal(t, 3, all.Total)
	require.Len(t, all.Entries, 3)
	assert.Equal(t, []uuid.UUID{userB, orgC, userA},
		[]uuid.UUID{all.Entries[0].SubjectID, all.Entries[1].SubjectID, all.Entries[2].SubjectID}, "newest first")
	assert.Equal(t, "user-"+actor.String()[:8], all.Entries[0].ActorUsername)
	assert.JSONEq(t, `{"email":"b@finny.test"}`, string(all.Entries[0].Detail))
	assert.JSONEq(t, `null`, string(all.Entries[1].Detail))

	users, err := log.List(ctx, instanceaudit.Filter{ActorUserID: actor, SubjectType: instanceaudit.SubjectUser, Limit: 50})
	require.NoError(t, err)
	assert.Equal(t, 2, users.Total)

	one, err := log.List(ctx, instanceaudit.Filter{SubjectID: userA, Limit: 50})
	require.NoError(t, err)
	require.Equal(t, 1, one.Total)
	assert.Equal(t, instanceaudit.ActionCreateUser, one.Entries[0].Action)

	// The total counts every page, not this one.
	last, err := log.List(ctx, instanceaudit.Filter{ActorUserID: actor, Limit: 2, Offset: 2})
	require.NoError(t, err)
	assert.Equal(t, 3, last.Total)
	require.Len(t, last.Entries, 1)
	assert.Equal(t, userA, last.Entries[0].SubjectID)

	// Deleting the actor keeps what they did, without a name.
	_, err = testDB.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, actor)
	require.NoError(t, err)

	after, err := log.List(ctx, instanceaudit.Filter{ActorUserID: actor, Limit: 50})
	require.NoError(t, err)
	require.Len(t, after.Entries, 3)
	assert.Equal(t, actor, after.Entries[0].ActorUserID)
	assert.Empty(t, after.Entries[0].ActorUsername)
}
