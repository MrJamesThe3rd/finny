package database

import (
	"database/sql"
	"time"

	"github.com/google/uuid"
)

// The stores' domain types use pointers for optional values; sqlc's generated
// code uses the sql.Null types. These convert between the two.

// TimePtr is t's time, or nil when it is NULL.
func TimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}

	return &t.Time
}

// NullTime is t, or NULL when t is nil.
func NullTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}

	return sql.NullTime{Time: *t, Valid: true}
}

// StringPtr is s's string, or nil when it is NULL.
func StringPtr(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}

	return &s.String
}

// NullString is s, or NULL when s is nil.
func NullString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}

	return sql.NullString{String: *s, Valid: true}
}

// UUIDPtr is u's id, or nil when it is NULL.
func UUIDPtr(u uuid.NullUUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}

	return &u.UUID
}

// NullUUID is u, or NULL when u is nil.
func NullUUID(u *uuid.UUID) uuid.NullUUID {
	if u == nil {
		return uuid.NullUUID{}
	}

	return uuid.NullUUID{UUID: *u, Valid: true}
}
