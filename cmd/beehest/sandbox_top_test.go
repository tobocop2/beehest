package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// topPlaces are the places at the top of the work folder that a plan test replaces, relative to the folder.
func topPlaces() []string {
	return []string{".husky", ".githooks", ".git/hooks", ".claude/hooks"}
}

// settingsPlaces are the settings files of the agent CLI that the plan denies by one pattern, relative to the work folder.
func settingsPlaces() []string {
	return []string{".claude/settings.json", ".claude/settings.local.json"}
}

// topForms are the shapes of a link at a place: a link to itself and two links that point at each other.
func topForms() map[string]func(t *testing.T, path string) {
	return map[string]func(t *testing.T, path string){
		"self": func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.Symlink(filepath.Base(path), path))
		},
		"pair": func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.Symlink(".b", path))
			require.NoError(t, os.Symlink(filepath.Base(path), filepath.Join(filepath.Dir(path), ".b")))
		},
	}
}

// topPlan runs a step in the rig and returns the plan that it launched with.
func topPlan(t *testing.T, r *sandboxRig) agent.SandboxPlan {
	t.Helper()

	req := request()
	req.Sandbox = &model.Sandbox{}

	_, err := r.f.agents.Run(t.Context(), req)
	require.NoError(t, err)
	require.NotNil(t, r.f.spec.Sandbox)

	return *r.f.spec.Sandbox
}

// topLists returns the two write deny lists of a plan as one.
func topLists(plan agent.SandboxPlan) []string {
	return append(append([]string{}, plan.DenyWrite...), plan.DenyWritePatterns...)
}

// denyNames reports whether an entry of the list is the path, a pattern that matches it, or a path or a pattern below it.
func denyNames(list []string, path string) bool {
	for _, entry := range list {
		if match, _ := filepath.Match(entry, path); match || entry == path || strings.HasPrefix(entry, path+"/") { //nolint:errcheck // an entry that is no valid pattern names no path
			return true
		}
	}

	return false
}

// placeAt makes the folder of a place below the work folder, with nothing at the place, and returns the path of the place.
func placeAt(t *testing.T, work, place string) string {
	t.Helper()

	path := filepath.Join(work, place)
	require.NoError(t, os.RemoveAll(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))

	return path
}

func TestSandboxPlan_ALoopAtTheTopOfTheWorkFolderIsNotInTheDenyLists(t *testing.T) {
	t.Parallel()

	for _, place := range topPlaces() {
		for form, plant := range topForms() {
			t.Run(form+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				plan := topPlan(t, r)

				assert.False(t, denyNames(topLists(plan), filepath.Join(r.work, place)), "bubblewrap fails every command of the step on a deny path that loops")
			})
		}
	}
}

func TestSandboxPlan_AClaudeFolderThatLoopsLeavesNoEntryBelowIt(t *testing.T) {
	t.Parallel()

	for form, plant := range topForms() {
		t.Run(form, func(t *testing.T) {
			t.Parallel()

			r := newSandboxRig(t)
			plant(t, filepath.Join(r.work, ".claude"))

			plan := topPlan(t, r)
			lists := topLists(plan)

			for _, below := range []string{".claude/hooks", ".claude/settings.json", ".claude/settings.local.json", ".claude/other"} {
				assert.False(t, denyNames(lists, filepath.Join(r.work, below)), below)
			}

			assert.True(t, denyNames(lists, filepath.Join(r.work, ".husky")), "control: a place outside the loop stays listed")
		})
	}
}

func TestSandboxPlan_ASettingsFileThatLoopsLeavesTheSettingsPatternWhole(t *testing.T) {
	t.Parallel()

	for _, place := range settingsPlaces() {
		for form, plant := range topForms() {
			t.Run(form+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				plan := topPlan(t, r)

				assert.Contains(t, plan.DenyWritePatterns, filepath.Join(r.work, ".claude/settings*.json"), "the pattern names no path, so the plan keeps it whole")
			})
		}
	}
}

func TestSandboxPlan_ALinkThatDoesNotLoopAtTheTopStaysInTheDenyLists(t *testing.T) {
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
	}

	for _, place := range append(topPlaces(), settingsPlaces()...) {
		for shape, plant := range shapes {
			t.Run(shape+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				plan := topPlan(t, r)

				assert.True(t, denyNames(topLists(plan), filepath.Join(r.work, place)), "a write through it fails at the write, and the sandbox starts")
				assert.Contains(t, plan.DenyWritePatterns, filepath.Join(r.work, ".claude/settings*.json"), "control: with no loop the settings glob stays whole")
			})
		}
	}

	t.Run("claude folder", func(t *testing.T) {
		t.Parallel()

		r := newSandboxRig(t)
		require.NoError(t, os.Mkdir(filepath.Join(r.work, ".claude"), 0o700))

		plan := topPlan(t, r)

		assert.NotContains(t, plan.DenyWrite, filepath.Join(r.work, ".claude"), "the CLI keeps its state there")
		assert.True(t, denyNames(topLists(plan), filepath.Join(r.work, ".claude/hooks")), "control: the hooks of a real .claude folder are denied")
	})
}

func TestSandboxPlan_AHooksFolderOfTheGlobalConfigThatLoopsIsNotDenied(t *testing.T) {
	global := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	r := newSandboxRig(t)
	runGit(t, r.work, "config", "--file", global, "core.hooksPath", "ci/hooks")

	hooks := placeAt(t, r.work, "ci/hooks")
	require.NoError(t, os.Mkdir(hooks, 0o700))

	assert.Contains(t, topPlan(t, r).DenyWrite, hooks, "control: a hooks folder that is a real folder is denied")

	require.NoError(t, os.Remove(hooks))
	require.NoError(t, os.Symlink("hooks", hooks))

	assert.NotContains(t, topPlan(t, r).DenyWrite, hooks, "a hooks folder that loops is not denied")
}

func TestSandboxPlan_ALoopThatIsNotAHookPlaceChangesNothingAtTheTop(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	require.NoError(t, os.Symlink("loop", filepath.Join(r.work, "loop")))

	plan := topPlan(t, r)

	assert.ElementsMatch(t, []string{filepath.Join(r.work, ".git"), filepath.Join(r.work, ".husky"), filepath.Join(r.work, ".githooks")}, plan.DenyWrite)
	assert.Equal(t, hookPatterns(r.work), plan.DenyWritePatterns)
}

func TestSandboxFilters_ALoopAtTheGitFolderIsDropped(t *testing.T) {
	t.Parallel()

	for form, plant := range topForms() {
		t.Run(form, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			git := filepath.Join(dir, ".git")
			plant(t, git)

			assert.Empty(t, withoutLoops([]string{git}), "the closed path loops")
			assert.False(t, denyNames(withoutLoopPatterns(hookPatterns(dir)), git), "no pattern names the loop or a path below it")
			assert.True(t, denyNames(withoutLoopPatterns(hookPatterns(dir)), filepath.Join(dir, ".husky")), "control: a place outside the loop stays listed")
		})
	}

	t.Run("dangling link", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		git := filepath.Join(dir, ".git")
		require.NoError(t, os.Symlink("missing-target", git))

		assert.Equal(t, []string{git}, withoutLoops([]string{git}), "control: a link with no target stays closed")
		assert.True(t, denyNames(withoutLoopPatterns(hookPatterns(dir)), filepath.Join(git, "hooks")), "control: its hooks pattern stays")
	})
}
