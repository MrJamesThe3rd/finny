package instanceaudit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/instanceaudit/sqlcdb"
)

// Filter narrows a List. A zero field matches every entry.
type Filter struct {
	SubjectType string
	SubjectID   uuid.UUID
	ActorUserID uuid.UUID

	Limit  int
	Offset int
}

// Logged is one entry as read back. ActorUsername is empty once the actor's
// account is deleted; ActorUserID and Detail still say who and what.
type Logged struct {
	ID            uuid.UUID
	ActorUserID   uuid.UUID
	ActorUsername string
	Action        Action
	SubjectType   string
	SubjectID     uuid.UUID
	Detail        json.RawMessage
	At            time.Time
}

// Page is a List result: one page of entries, newest first, and how many
// entries match the filter across all pages.
type Page struct {
	Entries []Logged
	Total   int
}

// Log reads the instance audit log.
type Log struct {
	db *sql.DB
}

// NewLog returns a reader over db.
func NewLog(db *sql.DB) *Log {
	return &Log{db: db}
}

// List returns the entries matching f, newest first.
func (l *Log) List(ctx context.Context, f Filter) (Page, error) {
	q := sqlcdb.New(l.db)

	subjectType := sql.NullString{String: f.SubjectType, Valid: f.SubjectType != ""}
	subjectID := uuid.NullUUID{UUID: f.SubjectID, Valid: f.SubjectID != uuid.Nil}
	actor := uuid.NullUUID{UUID: f.ActorUserID, Valid: f.ActorUserID != uuid.Nil}

	rows, err := q.List(ctx, sqlcdb.ListParams{
		SubjectType: subjectType,
		SubjectID:   subjectID,
		ActorUserID: actor,
		RowLimit:    int32(f.Limit),
		RowOffset:   int32(f.Offset),
	})
	if err != nil {
		return Page{}, fmt.Errorf("listing instance audit entries: %w", err)
	}

	total, err := q.Count(ctx, sqlcdb.CountParams{
		SubjectType: subjectType,
		SubjectID:   subjectID,
		ActorUserID: actor,
	})
	if err != nil {
		return Page{}, fmt.Errorf("counting instance audit entries: %w", err)
	}

	page := Page{Entries: make([]Logged, len(rows)), Total: int(total)}
	for i, r := range rows {
		page.Entries[i] = Logged{
			ID:            r.ID,
			ActorUserID:   r.ActorUserID,
			ActorUsername: r.ActorUsername.String,
			Action:        Action(r.Action),
			SubjectType:   r.SubjectType,
			SubjectID:     r.SubjectID,
			Detail:        r.Detail,
			At:            r.At,
		}
	}

	return page, nil
}
