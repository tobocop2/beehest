package main

import (
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

// outerAdapter is a lineAdapter whose CLI has a sandbox of its own that needs the outer layer.
type outerAdapter struct{ lineAdapter }

func (outerAdapter) Profile() agent.Profile {
	return agent.Profile{Binary: "fakecli", Sandbox: true, OuterOS: "linux", BudgetFlag: "--max-budget-usd"}
}

// checkedLayer is an outer layer that counts its checks and fails them with err. The run of the fixture never starts it.
type checkedLayer struct {
	sandbox.Enforcer

	err    error
	checks int
}

func (c *checkedLayer) Check() error {
	c.checks++

	return c.err
}

// outerRig is a rig on Linux whose agent needs the outer layer there, with the layer given.
func outerRig(t *testing.T, layer sandbox.Enforcer) *sandboxRig {
	t.Helper()

	r := newSandboxRig(t)
	r.f.agents.adapter = func(model.Agent) agent.Adapter { return outerAdapter{} }
	r.f.agents.outer, r.f.agents.goos = layer, "linux"

	return r
}

func TestNewAgents_TakesBubblewrapFromThePathOfTheEngineAndTheSystemOfThisProcess(t *testing.T) {
	t.Parallel()

	built := newAgents(config.Config{}, flow.Options{Env: map[string]string{"PATH": "/opt/tools:/usr/bin"}}, treeAt(t.TempDir()), newAdapters(nil, nil, nil), nil)

	assert.Equal(t, bubblewrap.New("/opt/tools:/usr/bin"), built.outer)
	assert.Equal(t, runtime.GOOS, built.goos)
}

func TestAgentRun_AStepWhoseSandboxNeedsTheOuterLayerRunsUnderIt(t *testing.T) {
	t.Parallel()

	layer := &checkedLayer{}
	r := outerRig(t, layer)

	req := request()
	req.Sandbox = &model.Sandbox{}

	got, err := r.f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Same(t, layer, r.f.spec.Enforcer, "the run spec carries the outer layer")
	assert.Equal(t, 1, layer.checks, "the layer is checked before the step starts")
	assert.NotNil(t, r.f.spec.Sandbox)
}

func TestAgentRun_AStepWhoseOuterLayerCannotRunDoesNotStartAndTheNoteSaysWhy(t *testing.T) {
	t.Parallel()

	r := outerRig(t, &checkedLayer{err: errors.New("the sandbox enforcer cannot run here: bwrap: No permissions to create a new namespace")})

	req := request()
	req.Sandbox = &model.Sandbox{}

	got, err := r.f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "fakecli runs under bubblewrap on this system")
	assert.Contains(t, got.Note, "No permissions to create a new namespace", "the note holds the reason of bubblewrap")
	assert.Contains(t, got.Note, "The step did not start.")
	assert.Equal(t, 1, strings.Count(got.Note, "cannot run here"), "only the reason says that the enforcer cannot run here")
	assert.False(t, strings.HasSuffix(got.Note, "."), "the flow adds its own sentence after the note")
	assert.Nil(t, r.f.spec.Sandbox, "the agent never ran, with or without a sandbox")
}

func TestAgentRun_AStepWithNoSandboxGetsNoOuterLayer(t *testing.T) {
	t.Parallel()

	layer := &checkedLayer{}
	r := outerRig(t, layer)

	got, err := r.f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Nil(t, r.f.spec.Enforcer)
	assert.Zero(t, layer.checks)
}

func TestAgentRun_ASystemThatTheProfileDoesNotNameRunsTheStepUnderTheSandboxOfTheCliAlone(t *testing.T) {
	t.Parallel()

	for _, goos := range []string{"darwin", "windows"} {
		layer := &checkedLayer{}
		r := outerRig(t, layer)
		r.f.agents.goos = goos

		req := request()
		req.Sandbox = &model.Sandbox{}

		got, err := r.f.agents.Run(t.Context(), req)

		require.NoError(t, err)
		assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
		assert.Nil(t, r.f.spec.Enforcer, goos)
		assert.Zero(t, layer.checks, goos)
		assert.NotNil(t, r.f.spec.Sandbox, goos)
	}
}
