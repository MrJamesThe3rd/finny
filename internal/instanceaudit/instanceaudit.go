// Package instanceaudit records what the instance admin does: actions that
// reach past any one organization, such as creating users or restoring an
// organization. Organization-scoped changes go to package audit instead.
//
// Like audit.Record, Record takes the caller's transaction, so the record
// commits or rolls back with the change it describes.
package instanceaudit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/instanceaudit/sqlcdb"
)

// ErrNoActor is returned for an entry with no actor or no subject. A row
// without them looks like attribution while being none.
var ErrNoActor = errors.New("instance audit entry needs an actor and a subject")

// Action is what the admin did.
type Action string

const (
	ActionCreateUser Action = "create_user"
	ActionDeleteUser Action = "delete_user"
	ActionRestoreOrg Action = "restore_org"
)

// Subject types.
const (
	SubjectUser         = "user"
	SubjectOrganization = "organization"
)

// Entry is one instance_audit_log row. Detail is what identifies the subject
// to a person reading the log later, such as an email or a name; never a
// secret.
type Entry struct {
	ActorUserID uuid.UUID
	Action      Action
	SubjectType string
	SubjectID   uuid.UUID
	Detail      map[string]any
}

// Record writes e inside tx.
func Record(ctx context.Context, tx sqlcdb.DBTX, e Entry) error {
	if e.ActorUserID == uuid.Nil || e.SubjectID == uuid.Nil {
		return ErrNoActor
	}

	var detail json.RawMessage

	if e.Detail != nil {
		b, err := json.Marshal(e.Detail)
		if err != nil {
			return fmt.Errorf("marshalling detail: %w", err)
		}

		detail = b
	}

	err := sqlcdb.New(tx).Record(ctx, sqlcdb.RecordParams{
		ActorUserID: e.ActorUserID,
		Action:      string(e.Action),
		SubjectType: e.SubjectType,
		SubjectID:   e.SubjectID,
		Detail:      detail,
	})
	if err != nil {
		return fmt.Errorf("recording instance audit entry: %w", err)
	}

	return nil
}
