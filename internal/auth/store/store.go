// Package store is the users and sessions store, written with sqlc: the
// queries are in ../queries.sql and the code in ../sqlcdb is generated from
// them.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/auth/sqlcdb"
	"github.com/MrJamesThe3rd/finny/internal/database"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit"
)

var _ auth.Repository = (*Store)(nil)

// Store is the Postgres implementation of auth.Repository.
type Store struct {
	db *sql.DB
	q  *sqlcdb.Queries
}

func New(db *sql.DB) *Store {
	return &Store{db: db, q: sqlcdb.New(db)}
}

// CreateUser inserts the user and records the instance admin in ctx as the
// one who created it.
func (s *Store) CreateUser(ctx context.Context, user *auth.User) error {
	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		err := s.q.WithTx(tx).CreateUser(ctx, sqlcdb.CreateUserParams{
			ID:           user.ID,
			Email:        user.Email,
			Username:     user.Username,
			Name:         user.Name,
			PasswordHash: user.PasswordHash,
			IsAdmin:      user.IsAdmin,
			CreatedAt:    user.CreatedAt,
			UpdatedAt:    user.UpdatedAt,
		})
		if database.IsUniqueViolation(err) {
			return auth.ErrUserExists
		}

		if err != nil {
			return fmt.Errorf("creating user: %w", err)
		}

		return instanceaudit.Record(ctx, tx, instanceaudit.Entry{
			ActorUserID: auth.UserID(ctx),
			Action:      instanceaudit.ActionCreateUser,
			SubjectType: instanceaudit.SubjectUser,
			SubjectID:   user.ID,
			Detail: map[string]any{
				"email": user.Email, "username": user.Username, "is_admin": user.IsAdmin,
			},
		})
	})
}

func (s *Store) GetUserByID(ctx context.Context, id uuid.UUID) (*auth.User, error) {
	row, err := s.q.GetUserByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, auth.ErrUserNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("getting user by id: %w", err)
	}

	return toUser(sqlcdb.GetUserByLoginRow(row)), nil
}

func (s *Store) GetUserByLogin(ctx context.Context, login string) (*auth.User, error) {
	row, err := s.q.GetUserByLogin(ctx, login)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, auth.ErrUserNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("getting user by login: %w", err)
	}

	return toUser(row), nil
}

// ListUsers returns all users ordered by creation date, without their
// password hashes.
func (s *Store) ListUsers(ctx context.Context) ([]*auth.User, error) {
	rows, err := s.q.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing users: %w", err)
	}

	users := make([]*auth.User, 0, len(rows))
	for _, r := range rows {
		users = append(users, &auth.User{
			ID:          r.ID,
			Email:       r.Email,
			Username:    r.Username,
			Name:        r.Name,
			IsAdmin:     r.IsAdmin,
			CreatedAt:   r.CreatedAt,
			UpdatedAt:   r.UpdatedAt,
			LastLoginAt: database.TimePtr(r.LastLoginAt),
		})
	}

	return users, nil
}

func (s *Store) DeleteUser(ctx context.Context, id uuid.UUID) error {
	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)

		// Lock the user row first, so a concurrent AddMember waits rather than
		// slipping between the check below and the DELETE and surfacing as an
		// opaque 500 from ON DELETE RESTRICT.
		email, err := q.LockUserEmail(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return auth.ErrUserNotFound
		}

		if err != nil {
			return fmt.Errorf("locking user: %w", err)
		}

		hasMemberships, err := q.HasMemberships(ctx, id)
		if err != nil {
			return fmt.Errorf("checking memberships: %w", err)
		}

		if hasMemberships {
			return auth.ErrUserHasMemberships
		}

		// refresh_tokens.user_id is ON DELETE CASCADE, so the user's sessions
		// die with the row.
		if err := q.DeleteUser(ctx, id); err != nil {
			return fmt.Errorf("deleting user: %w", err)
		}

		return instanceaudit.Record(ctx, tx, instanceaudit.Entry{
			ActorUserID: auth.UserID(ctx),
			Action:      instanceaudit.ActionDeleteUser,
			SubjectType: instanceaudit.SubjectUser,
			SubjectID:   id,
			Detail:      map[string]any{"email": email},
		})
	})
}

func (s *Store) UpdateLastLogin(ctx context.Context, id uuid.UUID) error {
	if err := s.q.UpdateLastLogin(ctx, id); err != nil {
		return fmt.Errorf("updating last login: %w", err)
	}

	return nil
}

func (s *Store) CreateRefreshToken(ctx context.Context, token *auth.RefreshToken) error {
	err := s.q.CreateRefreshToken(ctx, sqlcdb.CreateRefreshTokenParams{
		ID:        token.ID,
		UserID:    token.UserID,
		TokenHash: token.TokenHash,
		ExpiresAt: token.ExpiresAt,
		CreatedAt: token.CreatedAt,
	})
	if err != nil {
		return fmt.Errorf("creating refresh token: %w", err)
	}

	return nil
}

func (s *Store) GetRefreshToken(ctx context.Context, tokenHash string) (*auth.RefreshToken, error) {
	row, err := s.q.GetRefreshToken(ctx, tokenHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, auth.ErrTokenNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("getting refresh token: %w", err)
	}

	return &auth.RefreshToken{
		ID:        row.ID,
		UserID:    row.UserID,
		TokenHash: row.TokenHash,
		ExpiresAt: row.ExpiresAt,
		RevokedAt: database.TimePtr(row.RevokedAt),
		CreatedAt: row.CreatedAt,
	}, nil
}

func (s *Store) RevokeRefreshToken(ctx context.Context, tokenHash string) error {
	n, err := s.q.RevokeRefreshToken(ctx, tokenHash)
	if err != nil {
		return fmt.Errorf("revoking refresh token: %w", err)
	}

	if n == 0 {
		return auth.ErrTokenNotFound
	}

	return nil
}

func (s *Store) RevokeAllRefreshTokens(ctx context.Context, userID uuid.UUID) error {
	if err := s.q.RevokeAllRefreshTokens(ctx, userID); err != nil {
		return fmt.Errorf("revoking all refresh tokens: %w", err)
	}

	return nil
}

func toUser(r sqlcdb.GetUserByLoginRow) *auth.User {
	return &auth.User{
		ID:           r.ID,
		Email:        r.Email,
		Username:     r.Username,
		Name:         r.Name,
		PasswordHash: r.PasswordHash,
		IsAdmin:      r.IsAdmin,
		CreatedAt:    r.CreatedAt,
		UpdatedAt:    r.UpdatedAt,
		LastLoginAt:  database.TimePtr(r.LastLoginAt),
	}
}
