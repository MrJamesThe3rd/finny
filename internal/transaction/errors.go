package transaction

import (
	"errors"

	"github.com/google/uuid"
)

var (
	ErrNotFound                = errors.New("transaction not found")
	ErrDocumentAlreadyAttached = errors.New("transaction already has a document")
)

// MaxBulkIDs caps how many transactions one bulk request may name.
const MaxBulkIDs = 500

// NotFoundError names the transactions of a bulk request that do not exist in
// the organization: never created, deleted, or another organization's, which
// all look the same. It matches ErrNotFound under errors.Is.
type NotFoundError struct {
	IDs []uuid.UUID
}

func (e *NotFoundError) Error() string { return "transactions not found" }

func (e *NotFoundError) Is(target error) bool { return target == ErrNotFound }

// missingIDs returns the ids that found does not contain, in the order given.
func missingIDs(ids []uuid.UUID, found map[uuid.UUID]bool) []uuid.UUID {
	var missing []uuid.UUID

	for _, id := range ids {
		if !found[id] {
			missing = append(missing, id)
		}
	}

	return missing
}

// CheckAllFound returns a *NotFoundError for the ids that found lacks, or nil.
func CheckAllFound(ids []uuid.UUID, found map[uuid.UUID]bool) error {
	if missing := missingIDs(ids, found); len(missing) > 0 {
		return &NotFoundError{IDs: missing}
	}

	return nil
}

// UniqueIDs drops repeated ids, keeping the first of each.
func UniqueIDs(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]bool, len(ids))
	out := make([]uuid.UUID, 0, len(ids))

	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}

	return out
}
