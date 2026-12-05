package claude_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent/claude"
)

func TestProfile_BindsExactlyTheSixPlacesThatTheCLIBindsItself(t *testing.T) {
	t.Parallel()

	want := []string{".git", ".git/hooks", ".claude", ".claude/hooks", ".claude/settings.json", ".claude/settings.local.json"}

	assert.Equal(t, want, claude.New(nil).Profile().Binds)
}
