package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// askingAdapter is a confiningAdapter whose Holds hook runs one call of /bin/echo through the Asker that it gets and keeps the result.
type askingAdapter struct {
	confiningAdapter
	got *model.CommandResult
}

func (a askingAdapter) Profile() agent.Profile {
	p := a.confiningAdapter.Profile()
	p.Resume = func(id string) []string { return []string{"--resume", id} }
	p.Holds = func(ctx context.Context, ask agent.Asker, _ map[string]string, _, dir, _ string) bool {
		*a.got = ask(ctx, agent.Question{Program: "/bin/echo", Dir: dir, Env: []string{"PATH=/usr/bin:/bin"}, Args: []string{"hi"}})

		return false
	}

	return p
}

// askedByAStep runs a step that follows a lost run, with the Holds hook of askingAdapter, and returns the result of the call that the hook made.
func askedByAStep(t *testing.T, sandboxed bool) model.CommandResult {
	t.Helper()

	var got model.CommandResult

	r := confiningRig(t, "landlock")
	r.f.agents.adapter = func(model.Agent) agent.Adapter { return askingAdapter{got: &got} }
	r.f.agents.enforcer = func(string) (sandbox.Enforcer, error) { return &fakeEnforcer{}, nil }

	req := request()
	req.Resume = ""
	req.Lost = &flow.LostRun{Session: "s-lost", Note: "the note", Continue: "continue"}

	if sandboxed {
		req.Sandbox = &model.Sandbox{}
	}

	_, err := r.f.agents.Run(t.Context(), req)
	require.NoError(t, err)

	return got
}

func TestAgentRun_TheCallOfTheHoldsHookOfASandboxedStepGoesThroughTheEnforcerOfTheStep(t *testing.T) {
	t.Parallel()

	got := askedByAStep(t, true)

	require.ErrorIs(t, got.SetupErr, errors.ErrUnsupported, "the call reached the start of the enforcer of the step, which refuses every start")
	assert.Equal(t, proc.ExitCapFailed, got.ExitCode)
	assert.Empty(t, got.Stdout, "the program never ran outside the enforcer")
}

func TestAgentRun_TheCallOfTheHoldsHookOfAStepWithNoSandboxRunsTheProgramAsItIs(t *testing.T) {
	t.Parallel()

	got := askedByAStep(t, false)

	require.NoError(t, got.SetupErr)
	assert.Equal(t, "hi\n", got.Stdout)
	assert.Zero(t, got.ExitCode)
}

func TestAskerOf_AStepWithNoAdapterAsksAsItIs(t *testing.T) {
	t.Parallel()

	got := askerOf(nil, flow.AgentRequest{}, stepReady{})(t.Context(), agent.Question{Program: "/bin/echo", Dir: t.TempDir(), Env: []string{"PATH=/usr/bin:/bin"}, Args: []string{"hi"}})

	assert.Equal(t, "hi\n", got.Stdout)
}
