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

func TestBoxOf_ALoopAtAPlaceThatTheCLIBindsStopsTheStepAndNamesThePath(t *testing.T) {
	t.Parallel()

	for _, place := range claudeBinds() {
		for form, plant := range topForms() {
			t.Run(form+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				result, started := bindRun(t, r, claudeBinds(), true)

				assert.False(t, started, "the agent must not start")
				assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
				assert.Contains(t, result.Note, "The step did not start")
				assert.Contains(t, result.Note, filepath.Join(r.work, place)+" is a link that loops")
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
	assert.Contains(t, result.Note, "is a link that loops")
	assert.Equal(t, 1, strings.Count(result.Note, "The step did not start"))
}

func TestBoxOf_ALinkThatDoesNotLoopAtABoundPlaceLeavesTheStepFree(t *testing.T) {
	t.Parallel()

	shapes := map[string]func(t *testing.T, path string){
		"real folder": func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.Mkdir(path, 0o700))
		},
		"dangling link": func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.Symlink("missing-target", path))
		},
		"link to a file": func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.WriteFile(path+".target", nil, 0o600))
			require.NoError(t, os.Symlink(filepath.Base(path)+".target", path))
		},
		"absent": func(t *testing.T, path string) { t.Helper() },
	}

	for _, place := range claudeBinds() {
		for shape, plant := range shapes {
			t.Run(shape+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				result, started := bindRun(t, r, claudeBinds(), true)

				if place == ".git" {
					// The clone check refuses a work folder whose .git is not a repository, with its own note.
					assert.NotContains(t, result.Note, "is a link that loops")

					return
				}

				assert.True(t, started, "the agent must start")
				assert.Empty(t, result.Note)
			})
		}
	}
}

func TestBoxOf_ALoopAtAPlaceOutsideTheBoundSixLeavesTheStepFree(t *testing.T) {
	t.Parallel()

	for _, place := range []string{".husky", ".githooks", "sub/.claude/hooks", "sub/.git/hooks"} {
		for form, plant := range topForms() {
			t.Run(form+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				result, started := bindRun(t, r, claudeBinds(), true)

				assert.True(t, started, "the step starts, as it did before the check")
				assert.Empty(t, result.Note)
			})
		}
	}
}

func TestBoxOf_AnAdapterThatBindsNoPlaceLeavesALoopAtTheClaudeHooksFree(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	topForms()["self"](t, placeAt(t, r.work, ".claude/hooks"))

	result, started := bindRun(t, r, nil, true)

	assert.True(t, started)
	assert.Empty(t, result.Note)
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

func TestBoundLoopNote_AnAdapterThatIsNilBindsNoPlace(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	topForms()["self"](t, placeAt(t, dir, ".git"))

	assert.Empty(t, boundLoopNote(nil, dir))
	assert.Contains(t, boundLoopNote(bindingAdapter{binds: claudeBinds()}, dir), filepath.Join(dir, ".git")+" is a link that loops")
}
