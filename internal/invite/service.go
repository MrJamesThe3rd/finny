package invite

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/org"
)

//go:generate mockgen -source=service.go -destination=repository_mock.go -package=invite
type Repository interface {
	// Create cancels any pending invite for the same organization and email,
	// then stores inv. Returns ErrAlreadyMember if the email is an active
	// member.
	Create(ctx context.Context, inv *Invite, tokenHash string) error
	ListUsable(ctx context.Context, orgID uuid.UUID) ([]*Invite, error)
	// Cancel locks the pending invite, asks may about its role, and cancels
	// it. Returns ErrNotFound or org.ErrRoleForbidden.
	Cancel(ctx context.Context, orgID, inviteID uuid.UUID, may org.MayActOn) error
	Preview(ctx context.Context, tokenHash string) (*Preview, error)
	// Accept joins user to the invite's organization, if the invite is
	// usable and for user's email. AcceptNewUser creates the account first,
	// with the invite's email. Both return ErrInvalid for any problem with
	// the invite; AcceptNewUser returns auth.ErrUserExists for a taken
	// username.
	Accept(ctx context.Context, tokenHash string, user *auth.User) error
	AcceptNewUser(ctx context.Context, tokenHash string, user *auth.User) error
}

// Authenticator checks an existing account's credentials.
type Authenticator interface {
	Authenticate(ctx context.Context, login, password string) (*auth.User, error)
}

type Service struct {
	repo  Repository
	authn Authenticator
	now   func() time.Time
}

func NewService(repo Repository, authn Authenticator) *Service {
	return &Service{repo: repo, authn: authn, now: time.Now}
}

// Create invites email into orgID with role, on behalf of the user in ctx,
// and returns the invite with its token. The token is shown once: only its
// hash is kept. The caller checks members:<role> first.
func (s *Service) Create(ctx context.Context, orgID uuid.UUID, email string, role org.Role) (*Invite, string, error) {
	if !role.Valid() {
		return nil, "", org.ErrInvalidRole
	}

	token := rand.Text()
	now := s.now()

	inv := &Invite{
		OrgID:     orgID,
		Email:     strings.TrimSpace(email),
		Role:      role,
		InvitedBy: auth.UserID(ctx),
		CreatedAt: now,
		ExpiresAt: now.Add(Lifetime),
	}

	if err := s.repo.Create(ctx, inv, auth.HashToken(token)); err != nil {
		return nil, "", err
	}

	return inv, token, nil
}

// List returns the organization's invites that can still be accepted,
// newest first.
func (s *Service) List(ctx context.Context, orgID uuid.UUID) ([]*Invite, error) {
	return s.repo.ListUsable(ctx, orgID)
}

// Cancel withdraws a pending invite. may must allow the invite's role.
func (s *Service) Cancel(ctx context.Context, orgID, inviteID uuid.UUID, may org.MayActOn) error {
	return s.repo.Cancel(ctx, orgID, inviteID, may)
}

// Lookup returns what the invite offers, or ErrInvalid.
func (s *Service) Lookup(ctx context.Context, token string) (*Preview, error) {
	if token == "" {
		return nil, ErrInvalid
	}

	return s.repo.Preview(ctx, auth.HashToken(token))
}

// AcceptAsExisting joins an existing account to the invite's organization,
// after checking its credentials. Wrong credentials, and an account whose
// email is not the invite's, are ErrInvalid like every other failure.
func (s *Service) AcceptAsExisting(ctx context.Context, token, login, password string) (*auth.User, error) {
	if token == "" {
		return nil, ErrInvalid
	}

	user, err := s.authn.Authenticate(ctx, login, password)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			return nil, ErrInvalid
		}

		return nil, fmt.Errorf("authenticating: %w", err)
	}

	if err := s.repo.Accept(ctx, auth.HashToken(token), user); err != nil {
		return nil, err
	}

	return user, nil
}

// AcceptAsNew creates an account with the invite's email and joins it to
// the invite's organization. The username and password rules are checked
// first and reported as themselves, since the person can fix them.
func (s *Service) AcceptAsNew(ctx context.Context, token string, account NewAccount) (*auth.User, error) {
	if token == "" {
		return nil, ErrInvalid
	}

	if err := auth.ValidateUsername(account.Username); err != nil {
		return nil, err
	}

	hash, err := auth.HashPassword(account.Password)
	if err != nil {
		return nil, err
	}

	now := s.now()
	user := &auth.User{
		ID:           uuid.New(),
		Username:     strings.TrimSpace(account.Username),
		Name:         strings.TrimSpace(account.Name),
		PasswordHash: hash,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	if err := s.repo.AcceptNewUser(ctx, auth.HashToken(token), user); err != nil {
		return nil, err
	}

	return user, nil
}
