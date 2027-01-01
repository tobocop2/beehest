package flow

import (
	"strings"
	"testing"
	"time"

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
	_, chosen, err := s.nextStart("", agentArgs{}, PhaseInput{})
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

// A call that names no runner starts twice on its fallback, and then the file drops the fallback, so the third start picks the login of the run.
// The next file names the fallback again. The walk finds the recorded pick and the finished run, so it picks nothing and starts nothing.
func TestStartRunner_ACallThatLostItsFallbackFindsItsRecordedPickAgain(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		r := newAccRig(t, base)
		r.logins.until = fallbackStart.Add(time.Hour)
		r.ends = map[string][]string{"12 a": {endNone}}
		r.childFails[testItem] = 1
		r.h.agents.hangAt = 2
		flow := bodyFlow(`agent(model = "paid", prompt = "prompts/a.md", outputs = ["verdict"], output_tries = 2, name = "a", ` + fallbackArg + ")\n" + `command(run = ["child"])` + "\n")
		r.kill(t, flow)
		r.logins.clock.set(fallbackStart.Add(2 * time.Hour))

		err := r.goOn(t, strings.Replace(flow, ", "+fallbackArg, "", 1))

		require.ErrorContains(t, err, errFake.Error())
		require.Equal(t, accFree+","+accFree+",alice/paid", ranOn(r.h.agents.seen()))

		picks := r.logins.picks()

		require.NoError(t, r.goOn(t, flow))
		assert.Equal(t, accFree+","+accFree+",alice/paid", ranOn(r.h.agents.seen()), "the finished call starts nothing")
		assert.Equal(t, picks, r.logins.picks(), "the login of the run has a record")
	})
}

// Both runners are spent, so the call sleeps until the earlier reset before its start. A resume finds the record of the sleep, then the record of the start.
func TestStartRunner_AResumeFindsTheRecordedSleepOfACallAgain(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		r := newAccRig(t, base)
		r.logins.refusals, r.logins.resetAt = 1, fallbackStart.Add(30*time.Millisecond)
		r.logins.standing = map[string]Standing{"oc-free": {State: StandingSpent, Reset: fallbackStart.Add(time.Hour)}}
		r.childFails[testItem] = 1
		r.engine, r.client, r.file = r.fails(t, bodyFlow(`agent(model = "paid", prompt = "prompts/a.md", name = "a", `+fallbackArg+")\n"+`command(run = ["child"])`+"\n"), errFake.Error())
		require.Equal(t, 2, r.logins.picks(), "one refusal, one sleep, one pick")

		require.NoError(t, r.goOn(t, ""))
		assert.Equal(t, "alice/paid", ranOn(r.h.agents.seen()), "the finished call starts nothing")
		assert.Equal(t, 2, r.logins.picks(), "the resume judges no runner again")
	})
}
