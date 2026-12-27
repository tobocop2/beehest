package agent_test

import (
	"strings"
	"testing"
	"time"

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
	assert.Equal(t, "provider limit", agent.Limit{Kind: agent.LimitProvider}.Name())
}

func TestLimit_OnlyAnOverloadAndAProviderLimitWithNoResetTimeBackOff(t *testing.T) {
	t.Parallel()

	reset := time.Unix(1795006800, 0)

	for name, tc := range map[string]struct {
		limit agent.Limit
		want  bool
	}{
		"overload":               {agent.Limit{Kind: agent.LimitOverload}, true},
		"undated provider limit": {agent.Limit{Kind: agent.LimitProvider}, true},
		"dated provider limit":   {agent.Limit{Kind: agent.LimitProvider, ResetsAt: reset}, false},
		"undated rate limit":     {agent.Limit{Kind: agent.LimitRate}, false},
		"undated spend limit":    {agent.Limit{Kind: agent.LimitSpend}, false},
	} {
		assert.Equal(t, tc.want, tc.limit.BacksOff(), name)
	}
}

func TestLimit_TheWordsOfTheProviderStayOnOneQuotedLineWithNoLoginOfAnAddress(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ text, want string }{
		"no words":               {" \n ", ""},
		"a plain text":           {"You exceeded your quota.", `. The provider said "You exceeded your quota."`},
		"lines and a quote":      {"Stop\nbeehest: the step \"fix\" passed", `. The provider said "Stop beehest: the step \"fix\" passed"`},
		"a terminal code":        {"red\x1b[1E\u202e now", `. The provider said "red[1E now"`},
		"a password":             {"see http://user:hunter2@host/v1 now", `. The provider said "see http://[redacted]@host/v1 now"`},
		"a password with a sign": {"see http://user:p@ss/w@host/v1", `. The provider said "see http://[redacted]@host/v1"`},
		"a token as the user":    {"see https://tok123@host/v1", `. The provider said "see https://[redacted]@host/v1"`},
		"an address":             {"see https://host/billing", `. The provider said "see https://host/billing"`},
		"a long text":            {strings.Repeat("a", 301), `. The provider said "` + strings.Repeat("a", 300) + `…"`},
	} {
		assert.Equal(t, tc.want, agent.Limit{Said: agent.ProviderText(tc.text)}.Words(), name)
	}
}

func TestForeignText_CleansTheTextBeforeTheKeysAreRemoved(t *testing.T) {
	t.Parallel()

	got := agent.ForeignText("no more for fake-\x1bkey-\u200b01\nand fake-other-02", nil, agent.Redactor("fake-key-01"), agent.Redactor("fake-other-02"))

	assert.Equal(t, "no more for [redacted] and [redacted]", got)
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
