package codex_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/codex"
)

const bashEvent = `{"session_id":"s","cwd":"/work","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git add -A"},"tool_use_id":"c1"}`

func TestDecodeHook_ReadsTheDirectoryAndTheCommandOfAShellCall(t *testing.T) {
	t.Parallel()

	call, err := codex.DecodeHook(bashEvent)

	require.NoError(t, err)
	assert.Equal(t, agent.HookCall{Dir: "/work", Command: "git add -A"}, call)
}

func TestDecodeHook_RefusesWhatIsNotAShellCallWithACommand(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"another_tool":       `{"cwd":"/work","tool_name":"apply_patch","tool_input":{"command":"x"}}`,
		"no_command":         `{"cwd":"/work","tool_name":"Bash","tool_input":{}}`,
		"not_json":           `not json`,
		"null":               `null`,
		"an_event_of_claude": `{"tool_name":"bash","tool_input":{"command":"ls"}}`,
	}

	for name, input := range cases {
		_, err := codex.DecodeHook(input)

		require.Error(t, err, name)
	}
}
