// Package store is the description mappings store, written with sqlc: the
// queries are in ../queries.sql and the code in ../sqlcdb is generated from
// them.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/MrJamesThe3rd/finny/internal/matching"
	"github.com/MrJamesThe3rd/finny/internal/matching/sqlcdb"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

var _ matching.Repository = (*Store)(nil)

type Store struct {
	q *sqlcdb.Queries
}

func New(db *sql.DB) *Store {
	return &Store{q: sqlcdb.New(db)}
}

func (s *Store) FindMatch(ctx context.Context, rawDescription string) (string, error) {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return "", err
	}

	preferred, err := s.q.FindMatch(ctx, sqlcdb.FindMatchParams{OrgID: orgID, RawDescription: rawDescription})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("finding match: %w", err)
	}

	return preferred, nil
}

func (s *Store) CreateMapping(ctx context.Context, rawPattern, preferredDescription string) error {
	orgID, err := org.OrgID(ctx)
	if err != nil {
		return err
	}

	err = s.q.UpsertMapping(ctx, sqlcdb.UpsertMappingParams{
		RawPattern:           rawPattern,
		PreferredDescription: preferredDescription,
		OrgID:                orgID,
	})
	if err != nil {
		return fmt.Errorf("creating mapping: %w", err)
	}

	return nil
}
