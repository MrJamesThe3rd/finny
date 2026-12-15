// Package invite lets owners and managers invite people into an
// organization by email, and lets the invited person join through a link.
//
// The link carries a random token in its fragment (/invite#<token>), so it
// reaches no server log; only the token's SHA-256 hash is stored. An invite
// is bound to one organization, one role and one email, can be used once,
// and expires after 7 days.
package invite

import (
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/MrJamesThe3rd/finny/internal/org"
)

// Lifetime is how long an invite link works.
const Lifetime = 7 * 24 * time.Hour

var (
	// ErrInvalid is every reason an invite cannot be looked up or accepted:
	// unknown, expired, used, cancelled, for another email, for an
	// organization that was deleted or already joined, or wrong credentials.
	// One answer, so a failed attempt reveals nothing about why.
	ErrInvalid = errors.New("invite is not valid")

	// ErrAlreadyMember is returned when inviting an email that is already an
	// active member of the organization.
	ErrAlreadyMember = errors.New("already a member of the organization")

	// ErrNotFound is returned when cancelling an invite that is not pending
	// in the caller's organization.
	ErrNotFound = errors.New("invite not found")
)

// Invite is a pending invitation, as the organization's members see it.
type Invite struct {
	ID        uuid.UUID
	OrgID     uuid.UUID
	Email     string
	Role      org.Role
	InvitedBy uuid.UUID
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Preview is what the person holding the link sees before accepting: which
// organization, what role, and whether to sign in or create an account.
type Preview struct {
	OrgName       string
	Email         string
	Role          org.Role
	ExpiresAt     time.Time
	AccountExists bool
}

// NewAccount is what a person without an account gives to accept an
// invite. The email is the invite's.
type NewAccount struct {
	Username string
	Name     string
	Password string
}
