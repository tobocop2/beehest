package main

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// confiningAdapter is a lineAdapter whose CLI has no sandbox of its own, so beehest runs it under an enforcer.
type confiningAdapter struct{ lineAdapter }

func (confiningAdapter) Profile() agent.Profile {
	return agent.Profile{Binary: "fakecli", Sandbox: true, Confine: true, BudgetFlag: "--max-budget-usd"}
}

// confiningRig is a rig whose agent has no sandbox of its own, and whose project asks for the enforcer named name.
func confiningRig(t *testing.T, name string) *sandboxRig {
	t.Helper()

	r := newSandboxRig(t)
	r.f.agents.adapter = func(model.Agent) agent.Adapter { return confiningAdapter{} }

	project := r.f.agents.projects["p"]
	project.SandboxEnforcer = name
	r.f.agents.projects["p"] = project

	return r
}

func TestAgentRun_AStepWhoseAgentHasNoSandboxOfItsOwnGetsTheEnforcerThatItsProjectAsksFor(t *testing.T) {
	t.Parallel()

	r := confiningRig(t, "landlock")
	fake := &fakeEnforcer{}

	var asked []string

	r.f.agents.enforcer = func(name string) (sandbox.Enforcer, error) {
		asked = append(asked, name)

		return fake, nil
	}

	req := request()
	req.Sandbox = &model.Sandbox{}

	got, err := r.f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeExited, got.Outcome)
	assert.Equal(t, []string{"landlock"}, asked, "the sandbox_enforcer value of the project picks the enforcer")
	assert.Same(t, fake, r.f.spec.Enforcer, "the run spec carries the enforcer that runs the whole CLI")
	assert.NotNil(t, r.f.spec.Sandbox)
}

func TestAgentRun_AStepWhoseEnforcerCannotRunDoesNotStartAndTheNoteNamesTheEnforcer(t *testing.T) {
	t.Parallel()

	r := confiningRig(t, "seatbelt")
	r.f.agents.enforcer = func(name string) (sandbox.Enforcer, error) {
		return nil, errors.New("the sandbox enforcer cannot run here: " + name + " is a macOS feature")
	}

	req := request()
	req.Sandbox = &model.Sandbox{}

	got, err := r.f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "fakecli has no sandbox of its own")
	assert.Contains(t, got.Note, "seatbelt is a macOS feature", "the note holds the reason of the enforcer")
	assert.Contains(t, got.Note, "The step did not start.")
	assert.Nil(t, r.f.spec.Sandbox, "the agent never ran")
}

func TestAgentRun_AStepThatNeedsNoConfinementNeverAsksForAnEnforcer(t *testing.T) {
	t.Parallel()

	asked := func(string) (sandbox.Enforcer, error) {
		t.Error("the step asked for an enforcer")

		return nil, errors.New("no enforcer")
	}

	own := newSandboxRig(t)
	own.f.agents.enforcer = asked
	req := request()
	req.Sandbox = &model.Sandbox{}

	_, err := own.f.agents.Run(t.Context(), req)
	require.NoError(t, err)
	assert.Nil(t, own.f.spec.Enforcer, "an agent with a sandbox of its own is not confined by beehest")

	off := confiningRig(t, "")
	off.f.agents.enforcer = asked
	req.Sandbox = nil

	_, err = off.f.agents.Run(t.Context(), req)
	require.NoError(t, err)
	assert.Nil(t, off.f.spec.Enforcer, "a step with no sandbox is not confined")
}

func TestEnforcerOf_AnAgentWithNoAdapterNeedsNoEnforcer(t *testing.T) {
	t.Parallel()

	r := confiningRig(t, "")
	r.f.agents.enforcer = func(string) (sandbox.Enforcer, error) { return nil, errors.New("asked") }

	enforcer, note := r.f.agents.enforcerOf("p", nil, &agent.SandboxPlan{})

	assert.Nil(t, enforcer)
	assert.Empty(t, note)
}

func TestAgentRun_AConfinedStepOfARunnerWithNoConfigFolderDoesNotStartAndTheNoteNamesConfigDir(t *testing.T) {
	t.Parallel()

	r := confiningRig(t, "seatbelt")
	r.f.agents.runners[0].ConfigDir = ""
	r.f.agents.enforcer = func(string) (sandbox.Enforcer, error) {
		t.Error("the step asked for an enforcer before its config folder was checked")

		return nil, errors.New("no enforcer")
	}

	req := request()
	req.Sandbox = &model.Sandbox{}

	got, err := r.f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "config_dir", "the note names the setting to fix")
	assert.Contains(t, got.Note, "fakecli has no default config folder")
	assert.Empty(t, r.f.spec.Prompt, "the agent never started")
}

func TestAgentRun_AStepThatIsNotConfinedStartsWithNoConfigFolder(t *testing.T) {
	t.Parallel()

	unsandboxed := confiningRig(t, "")
	unsandboxed.f.agents.runners[0].ConfigDir = ""

	got, err := unsandboxed.f.agents.Run(t.Context(), request())

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeExited, got.Outcome, "a step with no sandbox reads no login folder")

	own := newSandboxRig(t)
	own.f.agents.runners[0].ConfigDir = ""
	req := request()
	req.Sandbox = &model.Sandbox{}

	got, err = own.f.agents.Run(t.Context(), req)

	require.NoError(t, err)
	assert.Equal(t, agent.OutcomeExited, got.Outcome, "an agent with a sandbox of its own is not confined by beehest")
}

func TestConfinedFolderNote_AnAgentWithNoAdapterHasNoNote(t *testing.T) {
	t.Parallel()

	req := request()
	req.Sandbox = &model.Sandbox{}

	assert.Empty(t, confinedFolderNote(req, model.Runner{Name: "main"}, nil, ""))
}
