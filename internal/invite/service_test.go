package invite_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/MrJamesThe3rd/finny/internal/auth"
	"github.com/MrJamesThe3rd/finny/internal/invite"
)

type fakeAuthn struct {
	user *auth.User
	err  error
}

func (f fakeAuthn) Authenticate(context.Context, string, string) (*auth.User, error) {
	return f.user, f.err
}

// Wrong credentials are one more way an invite fails: the same answer as an
// expired link, and the store is never asked.
func TestService_AcceptAsExisting_WrongCredentialsAreInvalid(t *testing.T) {
	t.Parallel()

	repo := invite.NewMockRepository(gomock.NewController(t))
	svc := invite.NewService(repo, fakeAuthn{err: auth.ErrInvalidCredentials})

	_, err := svc.AcceptAsExisting(context.Background(), "token", "someone", "wrong-password")
	assert.ErrorIs(t, err, invite.ErrInvalid)
}

func TestService_AcceptAsExisting_PassesTheTokenHash(t *testing.T) {
	t.Parallel()

	user := &auth.User{Email: "a@finny.test"}
	repo := invite.NewMockRepository(gomock.NewController(t))
	repo.EXPECT().Accept(gomock.Any(), auth.HashToken("token"), user).Return(nil)

	got, err := invite.NewService(repo, fakeAuthn{user: user}).
		AcceptAsExisting(context.Background(), "token", "a@finny.test", "password")
	require.NoError(t, err)
	assert.Same(t, user, got)
}

// The account rules are checked before the invite is touched, and reported
// as themselves: the person can fix them.
func TestService_AcceptAsNew_ChecksTheAccountFirst(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		give invite.NewAccount
		want error
	}{
		{name: "ShortPassword", give: invite.NewAccount{Username: "maria", Password: "short"}, want: auth.ErrPasswordTooShort},
		{name: "LongPassword", give: invite.NewAccount{Username: "maria", Password: strings.Repeat("a", 73)}, want: auth.ErrPasswordTooLong},
		{name: "UsernameWithAt", give: invite.NewAccount{Username: "maria@x", Password: "long-enough"}, want: auth.ErrInvalidUsername},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			repo := invite.NewMockRepository(gomock.NewController(t))
			_, err := invite.NewService(repo, fakeAuthn{}).AcceptAsNew(context.Background(), "token", tt.give)
			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func TestService_EmptyTokenIsInvalid(t *testing.T) {
	t.Parallel()

	svc := invite.NewService(invite.NewMockRepository(gomock.NewController(t)), fakeAuthn{})

	_, err := svc.Lookup(context.Background(), "")
	assert.ErrorIs(t, err, invite.ErrInvalid)

	_, err = svc.AcceptAsNew(context.Background(), "", invite.NewAccount{Username: "maria", Password: "long-enough"})
	assert.ErrorIs(t, err, invite.ErrInvalid)
}
