package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

//go:generate mockgen -source=service.go -destination=repository_mock.go -package=auth
type Repository interface {
	// User operations
	CreateUser(ctx context.Context, user *User) error
	GetUserByID(ctx context.Context, id uuid.UUID) (*User, error)
	// GetUserByLogin finds a user matching login as email OR username.
	GetUserByLogin(ctx context.Context, login string) (*User, error)
	ListUsers(ctx context.Context) ([]*User, error)
	DeleteUser(ctx context.Context, id uuid.UUID) error
	UpdateLastLogin(ctx context.Context, id uuid.UUID) error

	// Refresh token operations
	CreateRefreshToken(ctx context.Context, token *RefreshToken) error
	GetRefreshToken(ctx context.Context, tokenHash string) (*RefreshToken, error)
	RevokeRefreshToken(ctx context.Context, tokenHash string) error
	RevokeAllRefreshTokens(ctx context.Context, userID uuid.UUID) error
}

// Service handles all authentication and user management logic.
type Service struct {
	repo          Repository
	secret        string
	accessExpiry  time.Duration
	refreshExpiry time.Duration
}

// NewService creates a Service. secret must be the raw JWT signing secret string.
func NewService(repo Repository, secret string, accessExpiry, refreshExpiry time.Duration) *Service {
	return &Service{
		repo:          repo,
		secret:        secret,
		accessExpiry:  accessExpiry,
		refreshExpiry: refreshExpiry,
	}
}

// LoginResult holds the tokens returned after a successful login or refresh.
type LoginResult struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
}

// Login authenticates a user by email or username + password.
// Returns ErrInvalidCredentials for any auth failure — never reveals which field is wrong.
func (s *Service) Login(ctx context.Context, login, password string) (*LoginResult, error) {
	user, err := s.Authenticate(ctx, login, password)
	if err != nil {
		return nil, err
	}

	return s.issueTokenPair(ctx, user)
}

// IssueTokens signs the user in: a new access and refresh token pair. For a
// user already proven some other way, such as by accepting an invite.
func (s *Service) IssueTokens(ctx context.Context, user *User) (*LoginResult, error) {
	return s.issueTokenPair(ctx, user)
}

// Authenticate checks an email or username, ignoring case, and a password,
// without signing in. Returns ErrInvalidCredentials for any mismatch, after
// the same bcrypt work whether or not the account exists.
func (s *Service) Authenticate(ctx context.Context, login, password string) (*User, error) {
	user, err := s.repo.GetUserByLogin(ctx, login)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			// Do the same bcrypt work as a wrong password, so the response
			// time does not reveal whether the account exists.
			_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))

			return nil, ErrInvalidCredentials
		}
		return nil, fmt.Errorf("get user: %w", err)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return nil, ErrInvalidCredentials
	}

	return user, nil
}

// Refresh validates the raw refresh token, revokes it, and issues a new token pair.
func (s *Service) Refresh(ctx context.Context, rawRefreshToken string) (*LoginResult, error) {
	hash := HashToken(rawRefreshToken)

	rt, err := s.repo.GetRefreshToken(ctx, hash)
	if err != nil {
		if errors.Is(err, ErrTokenNotFound) {
			return nil, ErrTokenInvalid
		}
		return nil, fmt.Errorf("get refresh token: %w", err)
	}

	if rt.RevokedAt != nil || time.Now().After(rt.ExpiresAt) {
		return nil, ErrTokenInvalid
	}

	user, err := s.repo.GetUserByID(ctx, rt.UserID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, ErrTokenInvalid
		}

		return nil, fmt.Errorf("get user: %w", err)
	}

	if err := s.repo.RevokeRefreshToken(ctx, hash); err != nil {
		// ErrTokenNotFound means a concurrent request already revoked it — treat as invalid.
		if errors.Is(err, ErrTokenNotFound) {
			return nil, ErrTokenInvalid
		}
		return nil, fmt.Errorf("revoke token: %w", err)
	}

	return s.issueTokenPair(ctx, user)
}

// Logout revokes the given raw refresh token.
// Treats already-revoked tokens as success — logout is idempotent.
func (s *Service) Logout(ctx context.Context, rawRefreshToken string) error {
	err := s.repo.RevokeRefreshToken(ctx, HashToken(rawRefreshToken))
	if err != nil && !errors.Is(err, ErrTokenNotFound) {
		return fmt.Errorf("revoke token: %w", err)
	}
	return nil
}

// CreateUserParams holds the inputs for creating a new user.
type CreateUserParams struct {
	Email    string
	Username string
	Name     string
	Password string
	IsAdmin  bool
}

// PasswordCost is the bcrypt cost for stored password hashes.
const PasswordCost = 12

// dummyPasswordHash is compared against when a login names no account. It is
// the hash of a random password that was thrown away, at PasswordCost, so it
// takes as long to check as a real one and matches nothing.
const dummyPasswordHash = "$2a$12$tD/blFQEkKIuWGCDLv1xMe0rzx2Hh3Vh3INU3CFx6P1ahTEOjSex."

// Password length limits. The maximum is bcrypt's: it ignores bytes past 72.
const (
	MinPasswordLength = 8
	MaxPasswordBytes  = 72
)

// ValidatePassword applies the password policy: at least 8 characters and
// at most 72 bytes. There is no breached-password list.
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return ErrPasswordTooShort
	}

	if len(password) > MaxPasswordBytes {
		return ErrPasswordTooLong
	}

	return nil
}

// ValidateUsername refuses a username containing '@', which login reads as
// an email. The users table has the same CHECK.
func ValidateUsername(username string) error {
	if strings.Contains(username, "@") {
		return ErrInvalidUsername
	}

	return nil
}

// HashPassword validates password against the policy and hashes it.
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), PasswordCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}

	return string(hash), nil
}

// CreateUser creates a new user, hashing their password with bcrypt cost 12.
// Returns ErrUserExists when the email or username is taken, ignoring case.
func (s *Service) CreateUser(ctx context.Context, params CreateUserParams) (*User, error) {
	if err := ValidateUsername(params.Username); err != nil {
		return nil, err
	}

	hash, err := HashPassword(params.Password)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	user := &User{
		ID:           uuid.New(),
		Email:        params.Email,
		Username:     params.Username,
		Name:         params.Name,
		PasswordHash: hash,
		IsAdmin:      params.IsAdmin,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	if err := s.repo.CreateUser(ctx, user); err != nil {
		if errors.Is(err, ErrUserExists) {
			return nil, err
		}

		return nil, fmt.Errorf("create user: %w", err)
	}

	return user, nil
}

// ListUsers returns all users.
func (s *Service) ListUsers(ctx context.Context) ([]*User, error) {
	return s.repo.ListUsers(ctx)
}

// DeleteUser removes a user by ID. Returns ErrUserHasMemberships when the user
// belongs to any organization: memberships.user_id is ON DELETE RESTRICT, so
// the alternative is an opaque 500 from the FK.
func (s *Service) DeleteUser(ctx context.Context, id uuid.UUID) error {
	return s.repo.DeleteUser(ctx, id)
}

// issueTokenPair creates a new access + refresh token for the given user.
func (s *Service) issueTokenPair(ctx context.Context, user *User) (*LoginResult, error) {
	accessToken, err := SignAccessToken(user, s.secret, s.accessExpiry)
	if err != nil {
		return nil, fmt.Errorf("sign access token: %w", err)
	}

	rawRefresh, err := GenerateRefreshToken()
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}

	now := time.Now()
	rt := &RefreshToken{
		ID:        uuid.New(),
		UserID:    user.ID,
		TokenHash: HashToken(rawRefresh),
		ExpiresAt: now.Add(s.refreshExpiry),
		CreatedAt: now,
	}
	if err := s.repo.CreateRefreshToken(ctx, rt); err != nil {
		return nil, fmt.Errorf("store refresh token: %w", err)
	}

	_ = s.repo.UpdateLastLogin(ctx, user.ID) // best-effort; don't fail login on this

	return &LoginResult{
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
		ExpiresAt:    now.Add(s.accessExpiry),
	}, nil
}
