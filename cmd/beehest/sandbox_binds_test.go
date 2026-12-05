package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// bindingAdapter is a lineAdapter whose CLI binds the places in its profile.
type bindingAdapter struct {
	lineAdapter

	binds []string
}

func (a bindingAdapter) Profile() agent.Profile {
	profile := a.lineAdapter.Profile()
	profile.Binds = a.binds

	return profile
}

// claudeBinds are the places that the Claude CLI binds, relative to the work folder.
func claudeBinds() []string {
	return []string{".git", ".git/hooks", ".claude", ".claude/hooks", ".claude/settings.json", ".claude/settings.local.json"}
}

// bindRun runs a sandboxed step in the rig, with an agent that binds the places, and returns the result and whether the agent started.
func bindRun(t *testing.T, r *sandboxRig, binds []string, sandboxed bool) (agent.Result, bool) {
	t.Helper()

	started := false
	run := r.f.agents.run
	r.f.agents.run = func(ctx context.Context, spec agent.Spec) agent.Result {
		started = true

		return run(ctx, spec)
	}
	r.f.agents.adapter = func(model.Agent) agent.Adapter { return bindingAdapter{binds: binds} }

	req := request()
	if sandboxed {
		req.Sandbox = &model.Sandbox{}
	}

	result, err := r.f.agents.Run(t.Context(), req)
	require.NoError(t, err)

	return result, started
}

func TestBoxOf_ALinkOfAnyKindAtAPlaceThatTheCLIBindsStopsTheStepAndNamesThePath(t *testing.T) {
	t.Parallel()

	for _, place := range claudeBinds() {
		for form, plant := range linkForms() {
			t.Run(form+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				result, started := bindRun(t, r, claudeBinds(), true)

				assert.False(t, started, "the agent must not start")
				assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
				assert.Contains(t, result.Note, "The step did not start")
				assert.Contains(t, result.Note, filepath.Join(r.work, place)+" is a link.")
			})
		}
	}
}

func TestBoxOf_ALoopAtTheParentOfABoundPlaceStopsTheStepWithOneNote(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	require.NoError(t, os.Symlink(".claude", filepath.Join(r.work, ".claude")))

	result, started := bindRun(t, r, []string{".claude/hooks"}, true)

	assert.False(t, started)
	assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
	assert.Contains(t, result.Note, filepath.Join(r.work, ".claude/hooks")+" is a link.")
	assert.Equal(t, 1, strings.Count(result.Note, "The step did not start"))
}

func TestBoxOf_APlaceThatTheCLIBindsAndIsNotALinkLeavesTheStepFree(t *testing.T) {
	t.Parallel()

	for _, place := range claudeBinds() {
		for shape, plant := range realForms() {
			t.Run(shape+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				result, started := bindRun(t, r, claudeBinds(), true)

				if place == ".git" {
					// The clone check refuses a work folder whose .git is not a repository, with its own note.
					assert.NotContains(t, result.Note, "is a link.")

					return
				}

				assert.True(t, started, "the agent must start")
				assert.Empty(t, result.Note)
			})
		}
	}
}

func TestBoxOf_AnAdapterThatBindsNoPlaceStillStopsForALinkAtTheClaudeHooks(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	path := placeAt(t, r.work, ".claude/hooks")
	topForms()["self"](t, path)

	assertRefusedAt(t, r, path)
}

func TestBoxOf_AStepWithNoSandboxStartsWithALoopAtABoundPlace(t *testing.T) {
	t.Parallel()

	for _, place := range claudeBinds() {
		t.Run(place, func(t *testing.T) {
			t.Parallel()

			r := newSandboxRig(t)
			topForms()["self"](t, placeAt(t, r.work, place))

			result, started := bindRun(t, r, claudeBinds(), false)

			assert.True(t, started)
			assert.Empty(t, result.Note)
		})
	}
}

func TestBoundLinkNote_AnAdapterThatIsNilBindsNoPlace(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	topForms()["self"](t, placeAt(t, dir, ".git"))

	assert.Empty(t, boundLinkNote(nil, dir))
	assert.Contains(t, boundLinkNote(bindingAdapter{binds: claudeBinds()}, dir), filepath.Join(dir, ".git")+" is a link.")
	assert.Empty(t, boundLinkNote(bindingAdapter{}, dir), "control: an adapter that binds no place has none to refuse")
}
