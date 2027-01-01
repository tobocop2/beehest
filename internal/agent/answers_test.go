package agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestAnswers_ThePricedTokensAddTheSurchargeOfTheCacheWrites(t *testing.T) {
	t.Parallel()

	answers := agent.Answers{Tokens: agent.Tokens{Input: 10, CachedInput: 4, Output: 2}, WriteSurcharge: 3}

	assert.Equal(t, agent.Tokens{Input: 13, CachedInput: 4, Output: 2}, answers.Priced())
	assert.Equal(t, int64(10), answers.Tokens.Input, "the count of the tokens does not move")
}
