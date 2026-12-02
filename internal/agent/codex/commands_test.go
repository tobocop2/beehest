package codex_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/chatcommands"
)

func TestCommandFiles_WriteASkillThatOnlyTheUserStartsAndRenameTheArgumentsAndTheCommands(t *testing.T) {
	t.Parallel()

	c := chatcommands.Command{Name: "run", Help: "Run it", ArgHint: "<item> [--workflow <file>]", Runs: []string{"run"}, Body: "Run $ARGUMENTS then {{cmd status}}\n\n"}
	want := "---\nname: beehest-run\ndescription: \"Run it. Arguments: <item> [--workflow <file>]\"\n---\n\n" +
		"This is the chat command beehest run. The user calls it with `$beehest-run`. The arguments are the words after the call in the message of the user, " +
		"and the text below writes them as <arguments>.\n\nRun <arguments> then $beehest-status\n"

	assert.Equal(t, map[string]string{
		"skills/beehest-run/SKILL.md":           want,
		"skills/beehest-run/agents/openai.yaml": "policy:\n  allow_implicit_invocation: false\n",
	}, codex.CommandFiles(c))
}
