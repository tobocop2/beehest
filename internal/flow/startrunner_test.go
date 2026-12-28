package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func TestRunPast_AReadThatFailsNamesWhatItRead(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.opened(t)
	whole := engine.ctx

	for read, words := range map[int]string{
		1: "read the steps of run " + testRun + ": the store failed",
		2: "list the agent phases: the store failed",
	} {
		engine.ctx = &failingRead{Context: whole, at: read}
		_, err := engine.readPast(testRun)
		require.ErrorContains(t, err, words)
	}

	engine.ctx = whole
}

func TestStartRunner_APastThatCannotBeReadStopsTheCallAndIsReadAgain(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.opened(t)
	whole := engine.ctx
	s := &script{e: engine, ctx: whole}

	engine.ctx = &failingRead{Context: whole, at: 1}
	_, chosen, err := s.nextStart(agentArgs{}, PhaseInput{})
	require.ErrorContains(t, err, "the store failed")
	assert.False(t, chosen)

	engine.ctx = &failingRead{Context: whole, at: 1}
	_, err = s.movesOn(agentArgs{}, PhaseInput{}, PhaseInput{}, agent.Limit{})
	require.ErrorContains(t, err, "the store failed")
	assert.Nil(t, s.past, "a read that failed is no past")

	engine.ctx = whole
	_, err = s.pastOf()
	require.NoError(t, err)
	assert.NotNil(t, s.past)
}

func TestStartRunner_AContextThatIsNoRunHasNoNextRecord(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.opened(t)
	s := &script{e: engine, ctx: engine.ctx, past: &runPast{}}

	_, _, err := s.nextRecord()

	require.ErrorContains(t, err, "read the step number")
}

func TestStartRunner_AKeptRunThatCannotBeReadStopsTheCall(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.opened(t)
	whole := engine.ctx
	s := &script{e: engine, ctx: whole, past: &runPast{}, keptAgents: endedAgents{"kept": {Step: "agent#1/read1"}}}

	engine.ctx = &failingRead{Context: whole, at: 1}
	_, found, err := s.keptStart(agentArgs{}, PhaseInput{})
	engine.ctx = whole

	require.ErrorContains(t, err, "list the agent phases: the store failed")
	assert.False(t, found)
}

func TestRunPast_ARunThatFailedBeforeItHadAnIDIsNotHeld(t *testing.T) {
	t.Parallel()

	past := &runPast{takers: map[string]string{}}
	past.take(PhaseInput{Call: "agent#1"}, "")

	assert.Empty(t, past.starts)
	assert.Empty(t, past.takers)
}
