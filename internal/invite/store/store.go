// Package store is the invites store, written with sqlc: the queries are in
// ../queries.sql and the code in ../sqlcdb is generated from them.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MrJamesThe3rd/finny/internal/audit"
	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/database"
	"github.com/MrJamesThe3rd/finny/internal/invite"
	"github.com/MrJamesThe3rd/finny/internal/invite/sqlcdb"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

var _ invite.Repository = (*Store)(nil)

type Store struct {
	db *sql.DB
}

func New(db *sql.DB) *Store {
	return &Store{db: db}
}

func (s *Store) Create(ctx context.Context, inv *invite.Invite, tokenHash string) error {
	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)

		member, err := q.IsActiveMember(ctx, sqlcdb.IsActiveMemberParams{OrgID: inv.OrgID, Email: inv.Email})
		if err != nil {
			return fmt.Errorf("checking membership: %w", err)
		}

		if member {
			return invite.ErrAlreadyMember
		}

		// Inviting again replaces the old invite, so its link stops working.
		if _, err := q.CancelPendingForEmail(ctx, sqlcdb.CancelPendingForEmailParams{
			OrgID: inv.OrgID, Email: inv.Email,
		}); err != nil {
			return fmt.Errorf("cancelling earlier invite: %w", err)
		}

		row, err := q.CreateInvite(ctx, sqlcdb.CreateInviteParams{
			OrgID:     inv.OrgID,
			Email:     inv.Email,
			Role:      string(inv.Role),
			TokenHash: tokenHash,
			InvitedBy: inv.InvitedBy,
			ExpiresAt: inv.ExpiresAt,
		})
		if err != nil {
			return fmt.Errorf("creating invite: %w", err)
		}

		*inv = *toInvite(row)

		return nil
	})
}

func (s *Store) ListUsable(ctx context.Context, orgID uuid.UUID) ([]*invite.Invite, error) {
	rows, err := sqlcdb.New(s.db).ListUsable(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing invites: %w", err)
	}

	invites := make([]*invite.Invite, 0, len(rows))
	for _, row := range rows {
		invites = append(invites, toInvite(row))
	}

	return invites, nil
}

func (s *Store) Cancel(ctx context.Context, orgID, inviteID uuid.UUID, may org.MayActOn) error {
	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)

		row, err := q.LockPendingForOrg(ctx, sqlcdb.LockPendingForOrgParams{ID: inviteID, OrgID: orgID})
		if errors.Is(err, sql.ErrNoRows) {
			return invite.ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("locking invite: %w", err)
		}

		if !may(org.Role(row.Role)) {
			return org.ErrRoleForbidden
		}

		if err := q.Cancel(ctx, inviteID); err != nil {
			return fmt.Errorf("cancelling invite: %w", err)
		}

		return nil
	})
}

func (s *Store) Preview(ctx context.Context, tokenHash string) (*invite.Preview, error) {
	row, err := sqlcdb.New(s.db).GetUsableByTokenHash(ctx, tokenHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, invite.ErrInvalid
	}

	if err != nil {
		return nil, fmt.Errorf("looking up invite: %w", err)
	}

	return &invite.Preview{
		OrgName:       row.OrgName,
		Email:         row.Email,
		Role:          org.Role(row.Role),
		ExpiresAt:     row.ExpiresAt,
		AccountExists: row.AccountExists,
	}, nil
}

func (s *Store) Accept(ctx context.Context, tokenHash string, user *auth.User) error {
	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)

		inv, err := lockUsable(ctx, q, tokenHash)
		if err != nil {
			return err
		}

		if !strings.EqualFold(inv.Email, user.Email) {
			return invite.ErrInvalid
		}

		return join(ctx, tx, q, inv, user.ID)
	})
}

func (s *Store) AcceptNewUser(ctx context.Context, tokenHash string, user *auth.User) error {
	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)

		inv, err := lockUsable(ctx, q, tokenHash)
		if err != nil {
			return err
		}

		user.Email = inv.Email

		err = q.InsertUser(ctx, sqlcdb.InsertUserParams{
			ID:           user.ID,
			Email:        user.Email,
			Username:     sql.NullString{String: user.Username, Valid: true},
			Name:         user.Name,
			PasswordHash: sql.NullString{String: user.PasswordHash, Valid: true},
		})
		if err != nil {
			return insertUserError(err)
		}

		return join(ctx, tx, q, inv, user.ID)
	})
}

// lockUsable locks the invite behind tokenHash if it can still be accepted.
// Two people racing on one link: the second waits here, then finds it used.
func lockUsable(ctx context.Context, q *sqlcdb.Queries, tokenHash string) (sqlcdb.Invite, error) {
	inv, err := q.LockUsableByTokenHash(ctx, tokenHash)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcdb.Invite{}, invite.ErrInvalid
	}

	if err != nil {
		return sqlcdb.Invite{}, fmt.Errorf("locking invite: %w", err)
	}

	return inv, nil
}

// join grants the invite's membership, uses up the invite, and records the
// grant with the joining user as its actor.
func join(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, inv sqlcdb.Invite, userID uuid.UUID) error {
	_, err := q.GrantMembership(ctx, sqlcdb.GrantMembershipParams{
		UserID: userID, OrgID: inv.OrgID, Role: inv.Role,
	})
	if errors.Is(err, sql.ErrNoRows) {
		// Already an active member: the invite has nothing to give.
		return invite.ErrInvalid
	}

	if err != nil {
		return fmt.Errorf("granting membership: %w", err)
	}

	if err := q.MarkAccepted(ctx, sqlcdb.MarkAcceptedParams{
		ID: inv.ID, AcceptedBy: uuid.NullUUID{UUID: userID, Valid: true},
	}); err != nil {
		return fmt.Errorf("marking invite accepted: %w", err)
	}

	return audit.Record(ctx, tx, audit.Entry{
		OrgID:       inv.OrgID,
		ActorUserID: userID,
		SubjectType: audit.SubjectMembership,
		SubjectID:   userID,
		Action:      audit.ActionGrant,
		NewValue:    map[string]any{"role": inv.Role, "invite_id": inv.ID, "invited_by": inv.InvitedBy},
	})
}

// insertUserError tells a taken username, which the person can change, from
// an email that already has an account, which means they should sign in
// instead and is reported like any other invalid invite.
func insertUserError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		if pgErr.ConstraintName == "users_username_lower_key" {
			return auth.ErrUserExists
		}

		return invite.ErrInvalid
	}

	return fmt.Errorf("creating user: %w", err)
}

func toInvite(row sqlcdb.Invite) *invite.Invite {
	return &invite.Invite{
		ID:        row.ID,
		OrgID:     row.OrgID,
		Email:     row.Email,
		Role:      org.Role(row.Role),
		InvitedBy: row.InvitedBy,
		CreatedAt: row.CreatedAt,
		ExpiresAt: row.ExpiresAt,
	}
}
