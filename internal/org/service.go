package org

import (
	"context"

	"github.com/google/uuid"
)

//go:generate mockgen -source=service.go -destination=repository_mock.go -package=org
type Repository interface {
	// ListForUser returns the organizations the user is an active member of,
	// each with the role they hold there.
	ListForUser(ctx context.Context, userID uuid.UUID) ([]*UserOrganization, error)
	ListMembers(ctx context.Context, orgID uuid.UUID) ([]*Member, error)
	// GetMembership returns the user's active membership, or ErrNotFound if it
	// does not exist or has been revoked.
	GetMembership(ctx context.Context, userID, orgID uuid.UUID) (*Membership, error)
	// CreateWithOwner creates the organization and its owner membership in one
	// transaction: an organization with no owner is unreachable.
	CreateWithOwner(ctx context.Context, o *Organization, ownerID uuid.UUID) error
	// Update renames the organization or changes its NIF, or both.
	Update(ctx context.Context, orgID uuid.UUID, params UpdateOrgParams) (*Organization, error)
	// Delete hides the organization from every member. Restore undoes it.
	Delete(ctx context.Context, orgID uuid.UUID) error
	Restore(ctx context.Context, orgID uuid.UUID) error
	ListDeleted(ctx context.Context) ([]*Organization, error)
	AddMember(ctx context.Context, m *Membership) error
	// RevokeMember and ChangeRole lock the organization's memberships, ask may
	// about the member's current role, and keep at least one owner.
	RevokeMember(ctx context.Context, orgID, userID uuid.UUID, may MayActOn) error
	ChangeRole(ctx context.Context, orgID, userID uuid.UUID, role Role, may MayActOn) error
}

// Service is the organization and membership domain logic.
type Service struct {
	repo Repository
}

func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

// ListForUser returns every organization the user currently has access to,
// with their role in each.
func (s *Service) ListForUser(ctx context.Context, userID uuid.UUID) ([]*UserOrganization, error) {
	return s.repo.ListForUser(ctx, userID)
}

// ListMembers returns the organization's active members, oldest first.
func (s *Service) ListMembers(ctx context.Context, orgID uuid.UUID) ([]*Member, error) {
	return s.repo.ListMembers(ctx, orgID)
}

// GetMembership is the authorization lookup behind the X-Org-ID header.
func (s *Service) GetMembership(ctx context.Context, userID, orgID uuid.UUID) (*Membership, error) {
	return s.repo.GetMembership(ctx, userID, orgID)
}

// CreateOrgParams holds the inputs for creating an organization.
type CreateOrgParams struct {
	Name string
	NIF  string
}

// Create creates an organization owned by ownerID.
func (s *Service) Create(ctx context.Context, ownerID uuid.UUID, params CreateOrgParams) (*Organization, error) {
	if err := ValidateNIF(params.NIF); err != nil {
		return nil, err
	}

	o := &Organization{Name: params.Name, NIF: params.NIF}
	if err := s.repo.CreateWithOwner(ctx, o, ownerID); err != nil {
		return nil, err
	}

	return o, nil
}

// UpdateOrgParams holds the fields an organization's settings can change.
// A nil field is left as it is; an empty NIF clears it.
type UpdateOrgParams struct {
	Name *string
	NIF  *string
}

// Update changes the organization's name or NIF and returns it as saved.
func (s *Service) Update(ctx context.Context, orgID uuid.UUID, params UpdateOrgParams) (*Organization, error) {
	if params.NIF != nil {
		if err := ValidateNIF(*params.NIF); err != nil {
			return nil, err
		}
	}

	return s.repo.Update(ctx, orgID, params)
}

// Delete soft-deletes the organization. Members lose access on their next
// request; nothing is purged.
func (s *Service) Delete(ctx context.Context, orgID uuid.UUID) error {
	return s.repo.Delete(ctx, orgID)
}

// Restore undoes Delete. Instance admin only. Returns ErrNotFound for an
// unknown organization and ErrNotDeleted for one that is not deleted.
func (s *Service) Restore(ctx context.Context, orgID uuid.UUID) error {
	return s.repo.Restore(ctx, orgID)
}

// ListDeleted returns the deleted organizations, most recently deleted first,
// so the instance admin can find one to restore.
func (s *Service) ListDeleted(ctx context.Context) ([]*Organization, error) {
	return s.repo.ListDeleted(ctx)
}

// AddMember grants userID the given role in orgID. Re-granting a revoked
// membership reactivates the existing row rather than adding a second one.
// Returns ErrMemberExists if userID is already an active member.
func (s *Service) AddMember(ctx context.Context, orgID, userID uuid.UUID, role Role) error {
	if !role.Valid() {
		return ErrInvalidRole
	}

	return s.repo.AddMember(ctx, &Membership{OrgID: orgID, UserID: userID, Role: role})
}

// RevokeMember revokes a membership. Returns ErrRoleForbidden when may
// refuses the member's role, and ErrLastOwner rather than remove an
// organization's last active owner.
func (s *Service) RevokeMember(ctx context.Context, orgID, userID uuid.UUID, may MayActOn) error {
	return s.repo.RevokeMember(ctx, orgID, userID, may)
}

// ChangeRole gives an active member a new role. may must allow both the
// member's current role and the new one. Returns ErrLastOwner rather than
// demote an organization's last active owner; ownership moves by promoting
// someone else first.
func (s *Service) ChangeRole(ctx context.Context, orgID, userID uuid.UUID, role Role, may MayActOn) error {
	if !role.Valid() {
		return ErrInvalidRole
	}

	if !may(role) {
		return ErrRoleForbidden
	}

	return s.repo.ChangeRole(ctx, orgID, userID, role, may)
}
