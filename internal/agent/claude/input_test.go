package claude_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
)

func TestInput_AMessageIsOneLineWithItsID(t *testing.T) {
	t.Parallel()

	input := claude.New(nil).Profile().Input
	require.NotNil(t, input)

	line := input.Line("id-1", "two\nlines")

	assert.NotContains(t, line, "\n")
	assert.JSONEq(t, `{"type":"user","uuid":"id-1","session_id":"","parent_tool_use_id":null,"message":{"role":"user","content":[{"type":"text","text":"two\nlines"}]}}`, line)
	assert.NotContains(t, input.Line("", "the prompt"), "uuid")
}

func TestCalls_OnlyAReplayedUserLineNamesAMessageInTheSession(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		line string
		want []string
	}{
		"replay":         {line: `{"type":"user","uuid":"id-1","isReplay":true,"message":{"role":"user","content":[]}}`, want: []string{"id-1"}},
		"tool_result":    {line: `{"type":"user","uuid":"id-1","message":{"role":"user","content":[]}}`},
		"no_uuid":        {line: `{"type":"user","isReplay":true}`},
		"assistant_line": {line: `{"type":"assistant","uuid":"id-1","isReplay":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, claude.New(nil).Calls(test.line).Told)
		})
	}
}
