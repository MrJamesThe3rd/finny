package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/audit"
	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/database"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

var _ org.Repository = (*Store)(nil)

type Store struct {
	db *sql.DB
}

func New(db *sql.DB) *Store {
	return &Store{db: db}
}

func (s *Store) ListForUser(ctx context.Context, userID uuid.UUID) ([]*org.UserOrganization, error) {
	const query = `
		SELECT o.id, o.name, COALESCE(o.nif, ''), o.created_at, m.role
		FROM organizations o
		JOIN memberships m ON m.org_id = o.id
		WHERE m.user_id = $1 AND m.revoked_at IS NULL AND o.deleted_at IS NULL
		ORDER BY o.created_at ASC
	`

	rows, err := s.db.QueryContext(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("listing organizations: %w", err)
	}
	defer rows.Close()

	var orgs []*org.UserOrganization

	for rows.Next() {
		var (
			o    org.UserOrganization
			role string
		)

		if err := rows.Scan(&o.ID, &o.Name, &o.NIF, &o.CreatedAt, &role); err != nil {
			return nil, fmt.Errorf("scanning organization: %w", err)
		}

		o.Role = org.Role(role)
		orgs = append(orgs, &o)
	}

	return orgs, rows.Err()
}

func (s *Store) ListMembers(ctx context.Context, orgID uuid.UUID) ([]*org.Member, error) {
	const query = `
		SELECT u.id, u.email, u.name, COALESCE(u.username, ''), m.role, m.created_at
		FROM memberships m
		JOIN users u ON u.id = m.user_id
		WHERE m.org_id = $1 AND m.revoked_at IS NULL
		ORDER BY m.created_at ASC
	`

	rows, err := s.db.QueryContext(ctx, query, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing members: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err below reports read failures

	members := []*org.Member{}

	for rows.Next() {
		var (
			m    org.Member
			role string
		)

		if err := rows.Scan(&m.UserID, &m.Email, &m.Name, &m.Username, &role, &m.JoinedAt); err != nil {
			return nil, fmt.Errorf("scanning member: %w", err)
		}

		m.Role = org.Role(role)
		members = append(members, &m)
	}

	return members, rows.Err()
}

func (s *Store) GetMembership(ctx context.Context, userID, orgID uuid.UUID) (*org.Membership, error) {
	const query = `
		SELECT m.id, m.user_id, m.org_id, m.role, m.created_at, m.revoked_at
		FROM memberships m
		JOIN organizations o ON o.id = m.org_id
		WHERE m.user_id = $1 AND m.org_id = $2 AND m.revoked_at IS NULL
		  AND o.deleted_at IS NULL
	`

	var (
		m       org.Membership
		roleStr string
	)

	err := s.db.QueryRowContext(ctx, query, userID, orgID).
		Scan(&m.ID, &m.UserID, &m.OrgID, &roleStr, &m.CreatedAt, &m.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		// Absent, deleted and not-yours are the same answer, deliberately —
		// see errors.go.
		return nil, org.ErrNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("getting membership: %w", err)
	}

	m.Role = org.Role(roleStr)

	return &m, nil
}

func (s *Store) CreateWithOwner(ctx context.Context, o *org.Organization, ownerID uuid.UUID) error {
	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		const orgQuery = `
			INSERT INTO organizations (name, nif)
			VALUES ($1, NULLIF($2, ''))
			RETURNING id, created_at
		`

		if err := tx.QueryRowContext(ctx, orgQuery, o.Name, o.NIF).Scan(&o.ID, &o.CreatedAt); err != nil {
			return fmt.Errorf("creating organization: %w", err)
		}

		const memberQuery = `INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, $3)`

		if _, err := tx.ExecContext(ctx, memberQuery, ownerID, o.ID, string(org.RoleOwner)); err != nil {
			return fmt.Errorf("creating owner membership: %w", err)
		}

		if err := audit.Record(ctx, tx, audit.Entry{
			OrgID:       o.ID,
			ActorUserID: ownerID,
			SubjectType: audit.SubjectOrganization,
			SubjectID:   o.ID,
			Action:      audit.ActionCreate,
			NewValue:    map[string]any{"name": o.Name, "nif": o.NIF},
		}); err != nil {
			return err
		}

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       o.ID,
			ActorUserID: ownerID,
			SubjectType: audit.SubjectMembership,
			SubjectID:   ownerID,
			Action:      audit.ActionGrant,
			NewValue:    map[string]any{"role": org.RoleOwner},
		})
	})
}

func (s *Store) Update(ctx context.Context, orgID uuid.UUID, params org.UpdateOrgParams) (*org.Organization, error) {
	actorID := auth.UserID(ctx)

	var o org.Organization

	err := database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		var before org.Organization

		const lock = `
			SELECT id, name, COALESCE(nif, ''), created_at FROM organizations
			WHERE id = $1 AND deleted_at IS NULL
			FOR UPDATE
		`

		err := tx.QueryRowContext(ctx, lock, orgID).Scan(&before.ID, &before.Name, &before.NIF, &before.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return org.ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("locking organization: %w", err)
		}

		o = before
		if params.Name != nil {
			o.Name = *params.Name
		}

		if params.NIF != nil {
			o.NIF = *params.NIF
		}

		if o.Name == before.Name && o.NIF == before.NIF {
			return nil
		}

		const update = `UPDATE organizations SET name = $2, nif = NULLIF($3, '') WHERE id = $1`

		if _, err := tx.ExecContext(ctx, update, orgID, o.Name, o.NIF); err != nil {
			return fmt.Errorf("updating organization: %w", err)
		}

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectOrganization,
			SubjectID:   orgID,
			Action:      audit.ActionUpdate,
			OldValue:    map[string]any{"name": before.Name, "nif": before.NIF},
			NewValue:    map[string]any{"name": o.Name, "nif": o.NIF},
		})
	})
	if err != nil {
		return nil, err
	}

	return &o, nil
}

func (s *Store) Delete(ctx context.Context, orgID uuid.UUID) error {
	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		const query = `
			UPDATE organizations SET deleted_at = NOW()
			WHERE id = $1 AND deleted_at IS NULL
		`

		res, err := tx.ExecContext(ctx, query, orgID)
		if err != nil {
			return fmt.Errorf("deleting organization: %w", err)
		}

		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return org.ErrNotFound
		}

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectOrganization,
			SubjectID:   orgID,
			Action:      audit.ActionDelete,
		})
	})
}

func (s *Store) Restore(ctx context.Context, orgID uuid.UUID) error {
	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		var (
			name      string
			deletedAt *time.Time
		)

		const lock = `SELECT name, deleted_at FROM organizations WHERE id = $1 FOR UPDATE`

		err := tx.QueryRowContext(ctx, lock, orgID).Scan(&name, &deletedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return org.ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("locking organization: %w", err)
		}

		if deletedAt == nil {
			return org.ErrNotDeleted
		}

		if _, err := tx.ExecContext(ctx, `UPDATE organizations SET deleted_at = NULL WHERE id = $1`, orgID); err != nil {
			return fmt.Errorf("restoring organization: %w", err)
		}

		if err := instanceaudit.Record(ctx, tx, instanceaudit.Entry{
			ActorUserID: actorID,
			Action:      instanceaudit.ActionRestoreOrg,
			SubjectType: instanceaudit.SubjectOrganization,
			SubjectID:   orgID,
			Detail:      map[string]any{"name": name, "deleted_at": deletedAt},
		}); err != nil {
			return err
		}

		// The organization's own history shows it came back too, so its
		// members can see who restored it.
		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectOrganization,
			SubjectID:   orgID,
			Action:      audit.ActionRestore,
			OldValue:    map[string]any{"deleted_at": deletedAt},
		})
	})
}

func (s *Store) ListDeleted(ctx context.Context) ([]*org.Organization, error) {
	const query = `
		SELECT id, name, COALESCE(nif, ''), created_at, deleted_at
		FROM organizations
		WHERE deleted_at IS NOT NULL
		ORDER BY deleted_at DESC
	`

	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("listing deleted organizations: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err below reports read failures

	orgs := []*org.Organization{}

	for rows.Next() {
		var o org.Organization

		if err := rows.Scan(&o.ID, &o.Name, &o.NIF, &o.CreatedAt, &o.DeletedAt); err != nil {
			return nil, fmt.Errorf("scanning organization: %w", err)
		}

		orgs = append(orgs, &o)
	}

	return orgs, rows.Err()
}

func (s *Store) AddMember(ctx context.Context, m *org.Membership) error {
	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		// Re-granting a revoked membership reactivates the existing row: the
		// table is append-only per (user, org), so a second row cannot exist.
		// An active row is left alone and returns nothing. Overwriting its role
		// here would bypass the last-owner check that role changes must pass.
		const query = `
			INSERT INTO memberships (user_id, org_id, role)
			VALUES ($1, $2, $3)
			ON CONFLICT (user_id, org_id) DO UPDATE
			    SET role = EXCLUDED.role, revoked_at = NULL
			    WHERE memberships.revoked_at IS NOT NULL
			RETURNING id, created_at
		`

		err := tx.QueryRowContext(ctx, query, m.UserID, m.OrgID, string(m.Role)).
			Scan(&m.ID, &m.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return org.ErrMemberExists
		}

		if err != nil {
			return fmt.Errorf("adding member: %w", err)
		}

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       m.OrgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectMembership,
			SubjectID:   m.UserID,
			Action:      audit.ActionGrant,
			NewValue:    map[string]any{"role": m.Role},
		})
	})
}

func (s *Store) RevokeMember(ctx context.Context, orgID, userID uuid.UUID, may org.MayActOn) error {
	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		target, err := lockActiveMembers(ctx, tx, orgID, userID, may)
		if err != nil {
			return err
		}

		if target.role == org.RoleOwner && target.owners <= 1 {
			return org.ErrLastOwner
		}

		const query = `
			UPDATE memberships SET revoked_at = NOW()
			WHERE org_id = $1 AND user_id = $2 AND revoked_at IS NULL
		`

		if _, err := tx.ExecContext(ctx, query, orgID, userID); err != nil {
			return fmt.Errorf("revoking membership: %w", err)
		}

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectMembership,
			SubjectID:   userID,
			Action:      audit.ActionRevoke,
			OldValue:    map[string]any{"role": target.role},
		})
	})
}

func (s *Store) ChangeRole(ctx context.Context, orgID, userID uuid.UUID, role org.Role, may org.MayActOn) error {
	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		target, err := lockActiveMembers(ctx, tx, orgID, userID, may)
		if err != nil {
			return err
		}

		if target.role == role {
			return nil
		}

		if target.role == org.RoleOwner && target.owners <= 1 {
			return org.ErrLastOwner
		}

		const query = `
			UPDATE memberships SET role = $3
			WHERE org_id = $1 AND user_id = $2 AND revoked_at IS NULL
		`

		if _, err := tx.ExecContext(ctx, query, orgID, userID, string(role)); err != nil {
			return fmt.Errorf("changing role: %w", err)
		}

		return audit.Record(ctx, tx, audit.Entry{
			OrgID:       orgID,
			ActorUserID: actorID,
			SubjectType: audit.SubjectMembership,
			SubjectID:   userID,
			Action:      audit.ActionUpdate,
			OldValue:    map[string]any{"role": target.role},
			NewValue:    map[string]any{"role": role},
		})
	})
}

// lockedMember is what lockActiveMembers learns: the member's role, and how
// many active owners the organization has.
type lockedMember struct {
	role   org.Role
	owners int
}

// lockActiveMembers locks every active membership of the organization, then
// asks may about the target's role. The lock is what makes the last-owner
// check safe: as a bare check-then-act, two concurrent revokes of an org's two
// owners both see a count of 2 and leave it ownerless. It also means may
// judges the role the change applies to.
func lockActiveMembers(ctx context.Context, tx *sql.Tx, orgID, userID uuid.UUID, may org.MayActOn) (lockedMember, error) {
	const query = `
		SELECT user_id, role FROM memberships
		WHERE org_id = $1 AND revoked_at IS NULL
		ORDER BY created_at ASC
		FOR UPDATE
	`

	rows, err := tx.QueryContext(ctx, query, orgID)
	if err != nil {
		return lockedMember{}, fmt.Errorf("locking memberships: %w", err)
	}
	defer rows.Close()

	var (
		target lockedMember
		found  bool
	)

	for rows.Next() {
		var (
			memberID uuid.UUID
			roleStr  string
		)

		if err := rows.Scan(&memberID, &roleStr); err != nil {
			return lockedMember{}, fmt.Errorf("scanning membership: %w", err)
		}

		if org.Role(roleStr) == org.RoleOwner {
			target.owners++
		}

		if memberID == userID {
			target.role = org.Role(roleStr)
			found = true
		}
	}

	if err := rows.Err(); err != nil {
		return lockedMember{}, fmt.Errorf("iterating memberships: %w", err)
	}

	if !found {
		return lockedMember{}, org.ErrNotFound
	}

	if !may(target.role) {
		return lockedMember{}, org.ErrRoleForbidden
	}

	return target, nil
}
