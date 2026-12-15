package auth

import "errors"

var (
	// ErrUserNotFound is returned when a user lookup finds no matching row.
	ErrUserNotFound = errors.New("user not found")

	// ErrInvalidCredentials is returned for bad login attempts. Always use this
	// instead of more specific errors to avoid leaking which field was wrong.
	ErrInvalidCredentials = errors.New("invalid credentials")

	// ErrTokenInvalid is returned when a refresh token is missing, expired, or revoked.
	ErrTokenInvalid = errors.New("invalid or expired token")

	// ErrTokenNotFound is returned by the repository when a refresh token hash
	// does not exist in the store. The service layer maps this to ErrTokenInvalid.
	ErrTokenNotFound = errors.New("refresh token not found")

	// ErrPasswordTooShort is returned when a password does not meet the minimum length.
	ErrPasswordTooShort = errors.New("password must be at least 8 characters")

	// ErrPasswordTooLong is returned for a password over 72 bytes. bcrypt
	// ignores everything past that, so a longer password would be accepted
	// with only its first 72 bytes checked.
	ErrPasswordTooLong = errors.New("password must be at most 72 bytes")

	// ErrInvalidUsername is returned for a username containing '@'. Login
	// takes an email or a username, and '@' is what tells them apart.
	ErrInvalidUsername = errors.New("username must not contain @")

	// ErrUserExists is returned when the email or username, ignoring case,
	// belongs to another account.
	ErrUserExists = errors.New("email or username already in use")

	// ErrUserHasMemberships is returned when deleting a user who holds
	// memberships. Those rows are append-only — a revoked membership is still
	// the record that someone had access during a period they signed off — so
	// a user who has ever belonged to an organization cannot be deleted.
	ErrUserHasMemberships = errors.New("user still has organization memberships")
)
