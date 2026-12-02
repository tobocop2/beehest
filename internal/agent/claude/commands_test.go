package claude_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/chatcommands"
)

func TestRenderCommand_WritesASkillThatOnlyTheUserStarts(t *testing.T) {
	t.Parallel()

	c := chatcommands.Command{Name: "go", Help: "Go now", ArgHint: "<item>", Runs: []string{"run", "item add"}, Body: "Body {{cmd run}}\n"}
	want := "---\ndescription: Go now\nargument-hint: <item>\nallowed-tools: Bash(beehest run:*), Bash(beehest item add:*)\ndisable-model-invocation: true\n---\n\nBody /beehest:run\n"
	assert.Equal(t, want, claude.RenderCommand(c))
	assert.Equal(t, "skills/go/SKILL.md", claude.CommandPath(c))
}
