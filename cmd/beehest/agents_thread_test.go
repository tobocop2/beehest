package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// threadAdapter is a resumeAdapter that reads "thread=<in>,<out>" as a result line that gives the token total of the session,
// and "total=<in>,<out>" as one that gives the token total of the run.
type threadAdapter struct{ resumeAdapter }

func (a threadAdapter) Calls(line string) agent.Seen {
	if rest, ok := strings.CutPrefix(line, "thread="); ok {
		seen := tokensOf(rest)
		seen.Thread = true

		return seen
	}

	if rest, ok := strings.CutPrefix(line, "total="); ok {
		return tokensOf(rest)
	}

	return a.resumeAdapter.Calls(line)
}

// tokensOf reads "<in>,<out>" as the total of a result line.
func tokensOf(text string) agent.Seen {
	in, out, _ := strings.Cut(text, ",")

	return agent.Seen{Usage: agent.Tokens{Input: tokenCount(in), Output: tokenCount(out)}, Counted: true, Total: true, Result: true}
}

// threadRun runs a request that follows the loss of session s-lost, whose earlier run ended with the thread total of 100 input and 20 output tokens.
// A transcript file makes the run resume the session. The CLI reports line.
func threadRun(t *testing.T, transcript bool, line string) agent.Result {
	t.Helper()

	f, req := lostFixture(t, threadAdapter{})
	f.extra = []string{line}
	req.Lost.Thread = agent.Tokens{Input: 100, Output: 20}

	if transcript {
		require.NoError(t, os.WriteFile(filepath.Join(f.agents.runners[0].ConfigDir, "s-lost.jsonl"), []byte("{}\n"), 0o600))
	}

	got, err := f.agents.Run(t.Context(), req)
	require.NoError(t, err)

	return got
}

func TestAgents_AResumedSessionCountsTheTokensOfTheRunLessTheThreadTotalOfTheEarlierRun(t *testing.T) {
	t.Parallel()

	got := threadRun(t, true, "thread=130,25")

	assert.True(t, got.Resumed)
	assert.Equal(t, agent.Tokens{Input: 30, Output: 5}, got.Tokens, "the tokens before the resume are not counted again")
	assert.Equal(t, agent.Tokens{Input: 130, Output: 25}, got.Thread, "the record keeps the raw total for the next resume")
}

func TestAgents_AResumedRunThatReportsNoTotalKeepsTheThreadTotalItWasGiven(t *testing.T) {
	t.Parallel()

	got := threadRun(t, true, "noise")

	assert.Equal(t, agent.Tokens{Input: 100, Output: 20}, got.Thread, "a run that a limit stopped before its first turn ended leaves the thread total as it was")
	assert.Equal(t, agent.Tokens{}, got.Tokens)
}

func TestAgents_ARunThatStartsFreshAfterALossCountsTheWholeTotalAsItsOwn(t *testing.T) {
	t.Parallel()

	got := threadRun(t, false, "thread=130,25")

	assert.False(t, got.Resumed)
	assert.Equal(t, agent.Tokens{Input: 130, Output: 25}, got.Tokens, "a new thread has no earlier run to take away")
	assert.Equal(t, agent.Tokens{Input: 130, Output: 25}, got.Thread)
}

func TestAgents_ACLIThatReportsTheTotalOfTheRunTakesNothingAway(t *testing.T) {
	t.Parallel()

	got := threadRun(t, true, "total=30,5")

	assert.Equal(t, agent.Tokens{Input: 30, Output: 5}, got.Tokens)
	assert.Equal(t, agent.Tokens{Input: 100, Output: 20}, got.Thread, "only a total of the session changes the thread total")
}

func TestSessionTap_ACountBelowItsBaselineIsZeroWhileTheOtherCountsKeepTheirDifference(t *testing.T) {
	t.Parallel()

	tap := newSessionTap(threadAdapter{}, agent.Prices{}, nil)
	tap.baseline = agent.Tokens{Input: 100, Output: 20}

	_, err := tap.Write([]byte("thread=90,30\n"))
	require.NoError(t, err)

	assert.Equal(t, agent.Tokens{Output: 10}, tap.spent("m", 0).Tokens, "each count is clamped at 0 alone")
	assert.Equal(t, agent.Tokens{Input: 90, Output: 30}, tap.threadTokens())
}
