package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// The dummy hash only hides which accounts exist while it costs the same as a
// real one. Raising PasswordCost without regenerating it would reopen the gap.
func TestDummyPasswordHashMatchesPasswordCost(t *testing.T) {
	cost, err := bcrypt.Cost([]byte(dummyPasswordHash))
	require.NoError(t, err)
	assert.Equal(t, PasswordCost, cost)
}
