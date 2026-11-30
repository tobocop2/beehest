package agent_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestSpend_APlusBKeepsTheDollarsAndEveryMark(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ a, b, want agent.Spend }{
		{agent.Spend{Cost: 1}, agent.Spend{Cost: 0.5}, agent.Spend{Cost: 1.5}},
		{agent.Spend{Cost: 1}, agent.Spend{Cost: 0.5, Estimated: true}, agent.Spend{Cost: 1.5, Estimated: true}},
		{agent.Spend{Cost: 1, Estimated: true}, agent.Spend{Unknown: true}, agent.Spend{Cost: 1, Estimated: true, Unknown: true}},
		{agent.Spend{Unknown: true}, agent.Spend{Cost: 2}, agent.Spend{Cost: 2, Unknown: true}},
		{agent.Spend{}, agent.Spend{}, agent.Spend{}},
	} {
		assert.Equal(t, tc.want, tc.a.Plus(tc.b), "%+v plus %+v", tc.a, tc.b)
	}
}

func TestPrices_HasSaysWhetherTheTableHoldsTheModel(t *testing.T) {
	t.Parallel()

	prices, err := agent.ParsePrices([]byte(`{"models":{"m":{"input":1,"output":2}}}`))
	require.NoError(t, err)

	assert.True(t, prices.Has("m"))
	assert.False(t, prices.Has("other"))
	assert.False(t, prices.Has(""))
}

func TestSpend_APlusBAddsEachTokenCountApart(t *testing.T) {
	t.Parallel()

	a := agent.Spend{InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4}
	b := agent.Spend{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheWriteTokens: 40}

	assert.Equal(t, agent.Spend{InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheWriteTokens: 44}, a.Plus(b))
}

func TestSpend_WithTokensSplitsTheInputIntoTheCountsThatDoNotOverlap(t *testing.T) {
	t.Parallel()

	got := agent.Spend{Cost: 2, Estimated: true}.WithTokens(agent.Tokens{Input: 100, CachedInput: 30, CacheWrite: 20, Output: 9, Reasoning: 4})

	assert.Equal(t, agent.Spend{Cost: 2, Estimated: true, InputTokens: 50, OutputTokens: 9, CacheReadTokens: 30, CacheWriteTokens: 20}, got, "the cost and its marks stay")
	assert.Equal(t, agent.Spend{CacheReadTokens: 20}, agent.Spend{}.WithTokens(agent.Tokens{Input: 10, CachedInput: 20}), "cached tokens past the input never make a negative count")
}

func TestSpend_TheTokenCountsLeaveAtZeroAndComeBackWithTheirKeys(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(agent.Spend{})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(raw))

	raw, err = json.Marshal(agent.Spend{InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4})
	require.NoError(t, err)
	assert.JSONEq(t, `{"input_tokens":1,"output_tokens":2,"cache_read_tokens":3,"cache_write_tokens":4}`, string(raw))
}
