package opencode_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/chatcommands"
)

func TestRenderCommand_WritesTheDescriptionOnlyAndRenamesTheSlashCommands(t *testing.T) {
	t.Parallel()

	c := chatcommands.Command{Name: "run", Help: "Run it", ArgHint: "<item> [--workflow <file>]", Runs: []string{"run"}, Body: "Body {{cmd run}}\n\n"}
	want := "---\ndescription: \"Run it. Arguments: <item> [--workflow <file>]\"\n---\n\nBody /beehest-run\n"
	assert.Equal(t, want, opencode.RenderCommand(c))
	assert.Equal(t, "commands/beehest-run.md", opencode.CommandPath(c))
}
