package agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestSpend_APlusBKeepsTheDollarsAndEveryMark(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ a, b, want agent.Spend }{
		{agent.Spend{Cost: 1}, agent.Spend{Cost: 0.5}, agent.Spend{Cost: 1.5}},
		{agent.Spend{Cost: 1}, agent.Spend{Cost: 0.5, Estimated: true}, agent.Spend{Cost: 1.5, Estimated: true, Firm: 1}},
		{agent.Spend{Cost: 1, Estimated: true}, agent.Spend{Unknown: true}, agent.Spend{Cost: 1, Estimated: true, Unknown: true}},
		{agent.Spend{Unknown: true}, agent.Spend{Cost: 2}, agent.Spend{Cost: 2, Unknown: true}},
		{agent.Spend{Tokens: agent.Tokens{Input: 5, Reasoning: 1}}, agent.Spend{Tokens: agent.Tokens{Input: 2, CachedInput: 1, Output: 3}}, agent.Spend{Tokens: agent.Tokens{Input: 7, CachedInput: 1, Output: 3, Reasoning: 1}}},
		{agent.Spend{Counted: true}, agent.Spend{}, agent.Spend{Counted: true}},
		{agent.Spend{}, agent.Spend{Counted: true}, agent.Spend{Counted: true}},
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

func TestLowerCap_IsTheLowerCapAndZeroIsNoCap(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ global, step, want float64 }{
		"no cap":             {0, 0, 0},
		"only the global":    {5, 0, 5},
		"only the step":      {0, 2, 2},
		"the step is lower":  {5, 2, 2},
		"the step is higher": {2, 5, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.InDelta(t, tc.want, agent.LowerCap(tc.global, tc.step), 0)
		})
	}
}
