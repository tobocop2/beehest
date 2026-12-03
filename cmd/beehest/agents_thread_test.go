package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/flow"
)

// threadAdapter is a resumeAdapter that reads "thread=<in>,<out>" as a result line that gives the token total of the session,
// and "total=<in>,<out>" as one that gives the token total of the run. Its transcript file holds "<in>,<out>", the token total of the session,
// unless noTotal is true: then its profile has no reader of that total.
type threadAdapter struct {
	resumeAdapter

	noTotal bool
}

func (a threadAdapter) Profile() agent.Profile {
	profile := a.resumeAdapter.Profile()
	if !a.noTotal {
		profile.SessionTotal = fileTotal
	}

	return profile
}

// fileTotal reads "<in>,<out>" from the transcript file, or gives zero tokens for a file that is missing.
func fileTotal(path string) agent.Tokens {
	text, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return agent.Tokens{}
	}

	return tokensOf(strings.TrimSpace(string(text))).Usage
}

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

// threadRun runs a step on adapter whose CLI reports line. Session s-lost, or "old" for a step with the resume keyword, has the transcript file that holds
// the total of 100 input and 20 output tokens, unless transcript is false. A lost step follows the loss of s-lost; any other step resumes "old".
func threadRun(t *testing.T, adapter threadAdapter, lost, transcript bool, line string) agent.Result {
	t.Helper()

	f, req := lostFixture(t, adapter)
	f.extra = []string{line}

	session := "s-lost"
	if !lost {
		req.Lost, req.Resume, session = nil, "old", "old"
	}

	if transcript {
		require.NoError(t, os.WriteFile(filepath.Join(f.agents.runners[0].ConfigDir, session+".jsonl"), []byte("100,20\n"), 0o600))
	}

	got, err := f.agents.Run(t.Context(), req)
	require.NoError(t, err)

	return got
}

func TestAgents_AStepThatResumesAfterALostRunCountsTheTokensOfTheRunLessTheTotalThatTheTranscriptHolds(t *testing.T) {
	t.Parallel()

	got := threadRun(t, threadAdapter{}, true, true, "thread=130,25")

	assert.True(t, got.Resumed)
	assert.Equal(t, agent.Tokens{Input: 30, Output: 5}, got.Tokens, "the tokens before the resume are not counted again")
}

func TestAgents_AStepWithTheResumeKeywordCountsTheTokensOfTheRunLessTheTotalThatTheTranscriptHolds(t *testing.T) {
	t.Parallel()

	got := threadRun(t, threadAdapter{}, false, true, "thread=130,25")

	assert.False(t, got.Resumed, "no lost run is replayed: the keyword resumes the session")
	assert.Equal(t, agent.Tokens{Input: 30, Output: 5}, got.Tokens, "a resume with no lost-run record counts from the transcript too")
}

func TestAgents_AResumeWhoseTranscriptHoldsNoTotalCountsTheWholeTotalAsItsOwn(t *testing.T) {
	t.Parallel()

	got := threadRun(t, threadAdapter{}, false, false, "thread=130,25")

	assert.Equal(t, agent.Tokens{Input: 130, Output: 25}, got.Tokens, "a missing file gives a baseline of zero")
}

func TestAgents_ARunThatStartsFreshAfterALossCountsTheWholeTotalAsItsOwn(t *testing.T) {
	t.Parallel()

	got := threadRun(t, threadAdapter{}, true, false, "thread=130,25")

	assert.False(t, got.Resumed)
	assert.Equal(t, agent.Tokens{Input: 130, Output: 25}, got.Tokens, "a new thread has no earlier run to take away")
}

func TestAgents_ACLIWithNoReaderOfTheSessionTotalTakesNothingAwayFromAResumedRun(t *testing.T) {
	t.Parallel()

	got := threadRun(t, threadAdapter{noTotal: true}, false, true, "thread=130,25")

	assert.Equal(t, agent.Tokens{Input: 130, Output: 25}, got.Tokens, "with no reader the baseline stays zero")
}

func TestAgents_ACLIThatReportsTheTotalOfTheRunTakesNothingAway(t *testing.T) {
	t.Parallel()

	got := threadRun(t, threadAdapter{}, true, true, "total=30,5")

	assert.Equal(t, agent.Tokens{Input: 30, Output: 5}, got.Tokens)
}

func TestSessionTap_ACountBelowItsBaselineIsZeroWhileTheOtherCountsKeepTheirDifference(t *testing.T) {
	t.Parallel()

	tap := newSessionTap(threadAdapter{}, agent.Prices{}, nil)
	tap.baseline = agent.Tokens{Input: 100, Output: 20}

	_, err := tap.Write([]byte("thread=90,30\n"))
	require.NoError(t, err)

	assert.Equal(t, agent.Tokens{Output: 10}, tap.spent("m", 0).Tokens, "each count is clamped at 0 alone")
}

func TestAgents_ATapOfARunWithNoAdapterStartsFromZeroEvenForAResume(t *testing.T) {
	t.Parallel()

	tap := agents{}.tapOf(nil, flow.AgentRequest{Resume: "old"}, t.TempDir(), "/work")

	assert.Equal(t, agent.Tokens{}, tap.baseline)
}
