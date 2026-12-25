package agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestNoUsage_IsAnUnknownReadingThatNamesTheAgent(t *testing.T) {
	t.Parallel()

	got := agent.NoUsage("robot")

	_, known := got.Usage()

	assert.False(t, known)
	assert.Equal(t, "the robot agent cannot report usage", got.Reason())
}

func TestProfile_LoginVarsNamesTheTokenAndThePasswordOfTheServer(t *testing.T) {
	t.Parallel()

	assert.Empty(t, agent.Profile{}.LoginVars())
	assert.Equal(t, []string{"CLI_TOKEN", "FAKE_PASSWORD"}, agent.Profile{TokenVar: "CLI_TOKEN", Server: cliServer{}}.LoginVars())
}

func TestLimit_NameNamesTheKindAndTheWindowOnlyWhenTheCLIGivesOne(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "rate limit five_hour", agent.Limit{Kind: agent.LimitRate, Window: "five_hour"}.Name())
	assert.Equal(t, "spend limit", agent.Limit{Kind: agent.LimitSpend}.Name(), "no window, no trailing space")
	assert.Equal(t, "overload", agent.Limit{Kind: agent.LimitOverload}.Name(), "an overload is no limit of a window")
}

func TestTokens_LessTakesAwayEveryCountAndStopsAtZero(t *testing.T) {
	t.Parallel()

	got := agent.Tokens{Input: 10, CachedInput: 5, Output: 3, Reasoning: 1}.Less(agent.Tokens{Input: 4, CachedInput: 6, Output: 3, Reasoning: 9})

	assert.Equal(t, agent.Tokens{Input: 6}, got, "a count below the one taken away is 0, never negative")

	below := agent.Tokens{Input: 1, CachedInput: 2, Output: 3, Reasoning: 4}.Less(agent.Tokens{Input: 10, CachedInput: 20, Output: 30, Reasoning: 40})

	assert.Equal(t, agent.Tokens{}, below, "a baseline above the total gives 0 for every count, not a negative count")
}

func TestTokens_AddSumsEveryCount(t *testing.T) {
	t.Parallel()

	got := agent.Tokens{Input: 1, CachedInput: 2, Output: 3, Reasoning: 4}.Add(agent.Tokens{Input: 10, CachedInput: 20, Output: 30, Reasoning: 40})

	assert.Equal(t, agent.Tokens{Input: 11, CachedInput: 22, Output: 33, Reasoning: 44}, got)
}
