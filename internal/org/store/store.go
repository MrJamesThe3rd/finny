// Package store is the organizations and memberships store, written with
// sqlc: the queries are in ../queries.sql and the code in ../sqlcdb is
// generated from them.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/audit"
	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/database"
	"github.com/MrJamesThe3rd/finny/internal/instanceaudit"
	"github.com/MrJamesThe3rd/finny/internal/org"
	"github.com/MrJamesThe3rd/finny/internal/org/sqlcdb"
)

var _ org.Repository = (*Store)(nil)

type Store struct {
	db *sql.DB
	q  *sqlcdb.Queries
}

func New(db *sql.DB) *Store {
	return &Store{db: db, q: sqlcdb.New(db)}
}

func (s *Store) ListForUser(ctx context.Context, userID uuid.UUID) ([]*org.UserOrganization, error) {
	rows, err := s.q.ListForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("listing organizations: %w", err)
	}

	var orgs []*org.UserOrganization
	for _, r := range rows {
		orgs = append(orgs, &org.UserOrganization{
			Organization: org.Organization{ID: r.ID, Name: r.Name, NIF: r.Nif, CreatedAt: r.CreatedAt},
			Role:         org.Role(r.Role),
		})
	}

	return orgs, nil
}

func (s *Store) ListMembers(ctx context.Context, orgID uuid.UUID) ([]*org.Member, error) {
	rows, err := s.q.ListMembers(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing members: %w", err)
	}

	members := []*org.Member{}
	for _, r := range rows {
		members = append(members, &org.Member{
			UserID:   r.ID,
			Email:    r.Email,
			Name:     r.Name,
			Username: r.Username,
			Role:     org.Role(r.Role),
			JoinedAt: r.CreatedAt,
		})
	}

	return members, nil
}

func (s *Store) GetMembership(ctx context.Context, userID, orgID uuid.UUID) (*org.Membership, error) {
	m, err := s.q.GetMembership(ctx, sqlcdb.GetMembershipParams{UserID: userID, OrgID: orgID})
	if errors.Is(err, sql.ErrNoRows) {
		// Absent, deleted and not-yours are the same answer, deliberately —
		// see errors.go.
		return nil, org.ErrNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("getting membership: %w", err)
	}

	return &org.Membership{
		ID:        m.ID,
		UserID:    m.UserID,
		OrgID:     m.OrgID,
		Role:      org.Role(m.Role),
		CreatedAt: m.CreatedAt,
		RevokedAt: database.TimePtr(m.RevokedAt),
	}, nil
}

func (s *Store) CreateWithOwner(ctx context.Context, o *org.Organization, ownerID uuid.UUID) error {
	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)

		row, err := q.CreateOrganization(ctx, sqlcdb.CreateOrganizationParams{Name: o.Name, Nif: o.NIF})
		if err != nil {
			return fmt.Errorf("creating organization: %w", err)
		}

		o.ID, o.CreatedAt = row.ID, row.CreatedAt

		if err := q.CreateMembership(ctx, sqlcdb.CreateMembershipParams{
			UserID: ownerID, OrgID: o.ID, Role: string(org.RoleOwner),
		}); err != nil {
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
		q := s.q.WithTx(tx)

		row, err := q.LockOrganization(ctx, orgID)
		if errors.Is(err, sql.ErrNoRows) {
			return org.ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("locking organization: %w", err)
		}

		before := org.Organization{ID: row.ID, Name: row.Name, NIF: row.Nif, CreatedAt: row.CreatedAt}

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

		if err := q.UpdateOrganization(ctx, sqlcdb.UpdateOrganizationParams{
			ID: orgID, Name: o.Name, Nif: o.NIF,
		}); err != nil {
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
		n, err := s.q.WithTx(tx).SoftDeleteOrganization(ctx, orgID)
		if err != nil {
			return fmt.Errorf("deleting organization: %w", err)
		}

		if n == 0 {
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
		q := s.q.WithTx(tx)

		row, err := q.LockOrganizationAnyState(ctx, orgID)
		if errors.Is(err, sql.ErrNoRows) {
			return org.ErrNotFound
		}

		if err != nil {
			return fmt.Errorf("locking organization: %w", err)
		}

		deletedAt := database.TimePtr(row.DeletedAt)
		if deletedAt == nil {
			return org.ErrNotDeleted
		}

		if err := q.RestoreOrganization(ctx, orgID); err != nil {
			return fmt.Errorf("restoring organization: %w", err)
		}

		if err := instanceaudit.Record(ctx, tx, instanceaudit.Entry{
			ActorUserID: actorID,
			Action:      instanceaudit.ActionRestoreOrg,
			SubjectType: instanceaudit.SubjectOrganization,
			SubjectID:   orgID,
			Detail:      map[string]any{"name": row.Name, "deleted_at": deletedAt},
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
	rows, err := s.q.ListDeleted(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing deleted organizations: %w", err)
	}

	orgs := []*org.Organization{}
	for _, r := range rows {
		orgs = append(orgs, &org.Organization{
			ID:        r.ID,
			Name:      r.Name,
			NIF:       r.Nif,
			CreatedAt: r.CreatedAt,
			DeletedAt: database.TimePtr(r.DeletedAt),
		})
	}

	return orgs, nil
}

func (s *Store) AddMember(ctx context.Context, m *org.Membership) error {
	actorID := auth.UserID(ctx)

	return database.InTx(ctx, s.db, func(tx *sql.Tx) error {
		row, err := s.q.WithTx(tx).AddMember(ctx, sqlcdb.AddMemberParams{
			UserID: m.UserID, OrgID: m.OrgID, Role: string(m.Role),
		})
		if errors.Is(err, sql.ErrNoRows) {
			// An active membership is left alone: see AddMember in queries.sql.
			return org.ErrMemberExists
		}

		if err != nil {
			return fmt.Errorf("adding member: %w", err)
		}

		m.ID, m.CreatedAt = row.ID, row.CreatedAt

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
		q := s.q.WithTx(tx)

		target, err := lockActiveMembers(ctx, q, orgID, userID, may)
		if err != nil {
			return err
		}

		if target.role == org.RoleOwner && target.owners <= 1 {
			return org.ErrLastOwner
		}

		if err := q.RevokeMembership(ctx, sqlcdb.RevokeMembershipParams{OrgID: orgID, UserID: userID}); err != nil {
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
		q := s.q.WithTx(tx)

		target, err := lockActiveMembers(ctx, q, orgID, userID, may)
		if err != nil {
			return err
		}

		if target.role == role {
			return nil
		}

		if target.role == org.RoleOwner && target.owners <= 1 {
			return org.ErrLastOwner
		}

		if err := q.ChangeRole(ctx, sqlcdb.ChangeRoleParams{
			OrgID: orgID, UserID: userID, Role: string(role),
		}); err != nil {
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
func lockActiveMembers(ctx context.Context, q *sqlcdb.Queries, orgID, userID uuid.UUID, may org.MayActOn) (lockedMember, error) {
	rows, err := q.LockActiveMembers(ctx, orgID)
	if err != nil {
		return lockedMember{}, fmt.Errorf("locking memberships: %w", err)
	}

	var (
		target lockedMember
		found  bool
	)

	for _, r := range rows {
		if org.Role(r.Role) == org.RoleOwner {
			target.owners++
		}

		if r.UserID == userID {
			target.role = org.Role(r.Role)
			found = true
		}
	}

	if !found {
		return lockedMember{}, org.ErrNotFound
	}

	if !may(target.role) {
		return lockedMember{}, org.ErrRoleForbidden
	}

	return target, nil
}
