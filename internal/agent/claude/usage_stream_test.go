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

func TestCalls_TheResultLineOfTheRecordedStreamReportsTheTokensOfTheWholeRun(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("testdata", "result-usage.jsonl"))
	require.NoError(t, err)

	var total agent.Tokens

	counted := 0

	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		seen := claude.New(nil).Calls(line)
		total = total.Add(seen.Usage)

		if seen.Counted {
			counted++
		}
	}

	assert.Equal(t, agent.Tokens{Input: 170012, CachedInput: 169000, Output: 340}, total, "the assistant lines add nothing: the result line holds the total")
	assert.Equal(t, 1, counted, "only the result line carries the count")
}

func TestCalls_AResultLineSaysWhetherItCarriesATokenCount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, line string
		want       agent.Tokens
		counted    bool
	}{
		{"no usage object", `{"type":"result","subtype":"success"}`, agent.Tokens{}, false},
		{"a usage object of zeros", `{"type":"result","usage":{"input_tokens":0,"output_tokens":0}}`, agent.Tokens{}, true},
		{"an empty usage object", `{"type":"result","usage":{}}`, agent.Tokens{}, false},
		{"a usage object of an unknown shape", `{"type":"result","usage":{"tokens_in":5,"tokens_out":2}}`, agent.Tokens{}, false},
		{"a usage that is no object", `{"type":"result","usage":"many"}`, agent.Tokens{}, false},
		{"a negative count reads as zero", `{"type":"result","usage":{"input_tokens":-5,"cache_read_input_tokens":7,"output_tokens":-1}}`, agent.Tokens{Input: 7, CachedInput: 7}, true},
		{"a count that is no number reads as zero", `{"type":"result","usage":{"input_tokens":"many","output_tokens":4}}`, agent.Tokens{Output: 4}, true},
		{"a count above the limit reads as the limit", `{"type":"result","usage":{"output_tokens":1e30}}`, agent.Tokens{Output: 1 << 53}, true},
		{"two models add up, and win over the usage object", `{"type":"result","usage":{"input_tokens":1,"output_tokens":1},"modelUsage":{"a":{"inputTokens":10,"cacheReadInputTokens":20,"cacheCreationInputTokens":30,"outputTokens":4},"b":{"inputTokens":100,"outputTokens":5}}}`, agent.Tokens{Input: 160, CachedInput: 20, Output: 9}, true},
		{"a model usage with no usage object", `{"type":"result","modelUsage":{"a":{"inputTokens":3}}}`, agent.Tokens{Input: 3}, true},
		{"a model usage with no count reads the usage object", `{"type":"result","usage":{"output_tokens":4},"modelUsage":{"a":{"in":3},"b":"x"}}`, agent.Tokens{Output: 4}, true},
		{"a model usage on a line that is not a result", `{"type":"assistant","modelUsage":{"a":{"inputTokens":3}}}`, agent.Tokens{}, false},
		{"a usage on a line that is not a result", `{"type":"assistant","usage":{"input_tokens":9}}`, agent.Tokens{}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			seen := claude.New(nil).Calls(tc.line)

			assert.Equal(t, tc.want, seen.Usage)
			assert.Equal(t, tc.counted, seen.Counted)
			assert.False(t, seen.Total && !strings.Contains(tc.line, `"modelUsage"`), "a line with no model total carries its own turn, so the caller adds the lines")
		})
	}
}

func TestCalls_OnlyTheModelTotalOfAnOlderCLIReplacesTheEarlierCounts(t *testing.T) {
	t.Parallel()

	const usage, all = `"usage":{"output_tokens":1}`, `"modelUsage":{"a":{"outputTokens":9}}`

	for name, test := range map[string]struct {
		line  string
		want  agent.Tokens
		total bool
	}{
		"turn_wins":             {line: usage + `,` + all + `,"model_usage_since_last_result":{"a":{"outputTokens":2},"b":{"outputTokens":3}}`, want: agent.Tokens{Output: 5}},
		"turn_without_a_model":  {line: usage + `,` + all + `,"model_usage_since_last_result":{}`, want: agent.Tokens{Output: 1}},
		"older_cli":             {line: usage + `,` + all, want: agent.Tokens{Output: 9}, total: true},
		"no_model_in_the_total": {line: usage + `,"modelUsage":{}`, want: agent.Tokens{Output: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			seen := claude.New(nil).Calls(`{"type":"result",` + test.line + `}`)

			assert.Equal(t, test.want, seen.Usage)
			assert.Equal(t, test.total, seen.Total)
			assert.True(t, seen.Counted)
		})
	}
}

func TestCalls_AResultLineGivesTheCostOfItsTurnWhenEachModelOfTheTurnHasOne(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		line   string
		want   float64
		priced bool
	}{
		"two_models":          {line: `{"type":"result","model_usage_since_last_result":{"a":{"costUSD":0.5},"b":{"costUSD":0.25}}}`, want: 0.75, priced: true},
		"no_model":            {line: `{"type":"result","model_usage_since_last_result":{}}`, priced: true},
		"a_free_model":        {line: `{"type":"result","model_usage_since_last_result":{"a":{"costUSD":0}}}`, priced: true},
		"one_model_no_cost":   {line: `{"type":"result","model_usage_since_last_result":{"a":{"costUSD":0.5},"b":{"outputTokens":1}}}`},
		"a_negative_cost":     {line: `{"type":"result","model_usage_since_last_result":{"a":{"costUSD":-1}}}`},
		"a_cost_of_text":      {line: `{"type":"result","model_usage_since_last_result":{"a":{"costUSD":"1"}}}`},
		"an_older_cli":        {line: `{"type":"result","total_cost_usd":3,"modelUsage":{"a":{"costUSD":3}}}`},
		"a_line_of_the_agent": {line: `{"type":"assistant","model_usage_since_last_result":{"a":{"costUSD":3}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			seen := claude.New(nil).Calls(test.line)

			assert.InDelta(t, test.want, seen.Turn, 1e-12)
			assert.Equal(t, test.priced, seen.TurnPriced)
		})
	}
}
