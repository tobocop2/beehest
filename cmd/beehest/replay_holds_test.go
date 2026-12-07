package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/flow"
)

// holdsAdapter is a resumeAdapter whose profile asks the CLI whether it holds a session, and whose transcript path names no file.
// The hook answers with answer, and it answers no when the context of the question ended.
type holdsAdapter struct {
	resumeAdapter
	answer bool
	asked  *[]string
}

func (a holdsAdapter) Profile() agent.Profile {
	p := a.resumeAdapter.Profile()
	p.Holds = func(ctx context.Context, _ agent.Asker, env map[string]string, configDir, dir, session string) bool {
		*a.asked = append(*a.asked, configDir+"|"+dir+"|"+session+"|"+env["MARK"])

		return a.answer && ctx.Err() == nil
	}

	return p
}

func holdsLost() flow.AgentRequest {
	return flow.AgentRequest{Prompt: "brief", Lost: &flow.LostRun{Session: "sid", Note: "the note", Continue: "continue"}}
}

func TestReplayOf_AStartAfterALostRunResumesASessionThatTheCLIHoldsWhenNoFileExistsForIt(t *testing.T) {
	t.Parallel()

	var asked []string

	adapter := holdsAdapter{answer: true, asked: &asked}

	request, resumed := replayOf(context.Background(), nil, holdsLost(), t.TempDir(), "/work", adapter, agent.PlainAsker)

	assert.True(t, resumed)
	assert.Equal(t, "sid", request.Resume)
	assert.Equal(t, "continue", request.Prompt)
	assert.Len(t, asked, 1)
}

func TestReplayOf_AStartAfterALostRunStartsAgainWithTheNoteWhenTheCLIDoesNotHoldTheSession(t *testing.T) {
	t.Parallel()

	var asked []string

	adapter := holdsAdapter{answer: false, asked: &asked}
	folder := t.TempDir()

	request, resumed := replayOf(context.Background(), map[string]string{"MARK": "m1"}, holdsLost(), folder, "/work", adapter, agent.PlainAsker)

	assert.False(t, resumed)
	assert.Empty(t, request.Resume)
	assert.Equal(t, "brief\n\nthe note", request.Prompt)
	assert.Equal(t, []string{folder + "|/work|sid|m1"}, asked, "the question names the login folder, the work folder, the session and carries the environment of the engine")
}

func TestReplayOf_TheQuestionToTheCLIRunsUnderTheContextOfTheStep(t *testing.T) {
	t.Parallel()

	var asked []string

	ctx, stop := context.WithCancel(context.Background())
	stop()

	request, resumed := replayOf(ctx, nil, holdsLost(), t.TempDir(), "/work", holdsAdapter{answer: true, asked: &asked}, agent.PlainAsker)

	assert.False(t, resumed, "a step whose context ended does not resume")
	assert.Equal(t, "brief\n\nthe note", request.Prompt)
	assert.Len(t, asked, 1)
}

func TestAgents_ALostStepAsksTheCLIWithTheEnvironmentOfTheEngineAndResumesWhatItHolds(t *testing.T) {
	t.Parallel()

	var asked []string

	f, req := lostFixture(t, holdsAdapter{answer: true, asked: &asked})
	f.agents.env = map[string]string{"MARK": "engine"}

	got, err := f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.True(t, got.Resumed)
	assert.Equal(t, "s-lost", f.spec.Resume)
	assert.Equal(t, []string{f.agents.runners[0].ConfigDir + "|" + f.spec.Dir + "|s-lost|engine"}, asked)
}

func TestReplayOf_ACLIWithNoResumeOptionIsNotAskedWhetherItHoldsTheSession(t *testing.T) {
	t.Parallel()

	var asked []string

	adapter := holdsNoResume{holdsAdapter{answer: true, asked: &asked}}

	request, resumed := replayOf(context.Background(), nil, holdsLost(), t.TempDir(), "/work", adapter, agent.PlainAsker)

	assert.False(t, resumed)
	assert.Equal(t, "brief\n\nthe note", request.Prompt)
	assert.Empty(t, asked)
}

// holdsNoResume is a holdsAdapter whose profile has no resume option.
type holdsNoResume struct{ holdsAdapter }

func (a holdsNoResume) Profile() agent.Profile {
	p := a.holdsAdapter.Profile()
	p.Resume = nil

	return p
}
