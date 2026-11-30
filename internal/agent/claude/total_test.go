package claude_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

func TestCalls_TheResultLineOfARecordedRunReportsTheTokensOfTheRunOnce(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("testdata", "result-usage.jsonl"))
	require.NoError(t, err)

	var totals []agent.Tokens
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		seen := claude.New(nil).Calls(line)
		totals = append(totals, seen.Total)

		assert.Zero(t, seen.Usage, "the price estimate never reads the tokens of Claude Code")
	}

	assert.Equal(t, []agent.Tokens{{}, {Input: 6, Output: 6}}, totals, "the assistant line repeats the usage of its message and counts for nothing")
}

func TestCalls_TheResultLineSplitsTheInputIntoTheUncachedTheCacheReadAndTheCacheWrite(t *testing.T) {
	t.Parallel()

	line := `{"type":"result","subtype":"success","usage":{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":300,"cache_creation_input_tokens":4000}}`

	assert.Equal(t, agent.Tokens{Input: 4310, CachedInput: 300, CacheWrite: 4000, Output: 20}, claude.New(nil).Calls(line).Total)
}

func TestCalls_ALineThatIsNoResultLineReportsNoRunTokens(t *testing.T) {
	t.Parallel()

	for name, line := range map[string]string{
		"an assistant line":  `{"type":"assistant","message":{"usage":{"input_tokens":9,"output_tokens":9}}}`,
		"a sub-agent line":   `{"type":"assistant","parent_tool_use_id":"toolu_1","message":{"usage":{"input_tokens":9}}}`,
		"a user line":        `{"type":"user","usage":{"input_tokens":9}}`,
		"a result with none": `{"type":"result","subtype":"success"}`,
	} {
		assert.Zero(t, claude.New(nil).Calls(line).Total, name)
	}
}

func TestCalls_ACapResultCountsItsTokensAndKeepsTheCost(t *testing.T) {
	t.Parallel()

	seen := claude.New(nil).Calls(`{"type":"result","subtype":"error_max_budget_usd","total_cost_usd":2.5,"usage":{"input_tokens":3,"output_tokens":4}}`)

	assert.Equal(t, agent.Tokens{Input: 3, Output: 4}, seen.Total)
	assert.InDelta(t, 2.5, seen.Cost, 0)
	assert.Equal(t, agent.StopBudget, seen.Stop)
}

func TestCalls_ACountThatIsNoNumberIsNegativeOrTooLargeReadsAsZero(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, usage string
		want        agent.Tokens
	}{
		{"no usage", ``, agent.Tokens{}},
		{"usage that is no object", `,"usage":"many"`, agent.Tokens{}},
		{"a count that is no number", `,"usage":{"input_tokens":"many","output_tokens":4}`, agent.Tokens{Output: 4}},
		{"a negative count", `,"usage":{"input_tokens":-5,"output_tokens":4}`, agent.Tokens{Output: 4}},
		{"a count past the range", `,"usage":{"input_tokens":1e300,"output_tokens":4}`, agent.Tokens{Output: 4}},
		{"a null cache read", `,"usage":{"cache_read_input_tokens":null,"output_tokens":4}`, agent.Tokens{Output: 4}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, claude.New(nil).Calls(`{"type":"result","subtype":"success"`+tc.usage+`}`).Total)
		})
	}
}
