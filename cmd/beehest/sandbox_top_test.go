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
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// topPlaces are the places at the top of the work folder that a plan test replaces, relative to the folder.
func topPlaces() []string {
	return []string{".husky", ".githooks", ".git/hooks", ".claude/hooks"}
}

// nestedPlaces are the hook places one level below the top of the work folder that the walk lists, relative to the folder.
func nestedPlaces() []string {
	return []string{"sub/.husky", "sub/.githooks", "sub/.git/hooks", "sub/.claude/hooks", "sub/.claude/settings.json"}
}

// settingsPlaces are the settings files of the agent CLI that the plan denies by one pattern, relative to the work folder.
func settingsPlaces() []string {
	return []string{".claude/settings.json", ".claude/settings.local.json"}
}

// topForms are the shapes of a link that loops at a place: a link to itself and two links that point at each other.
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

// linkForms are the shapes of a link at a place: the two loops of topForms, a link with no target, a link to a real folder and a link to a real file.
func linkForms() map[string]func(t *testing.T, path string) {
	forms := topForms()
	forms["dangling"] = func(t *testing.T, path string) {
		t.Helper()
		require.NoError(t, os.Symlink("missing-target", path))
	}
	forms["to a folder"] = func(t *testing.T, path string) {
		t.Helper()
		require.NoError(t, os.Mkdir(path+".target", 0o700))
		require.NoError(t, os.Symlink(filepath.Base(path)+".target", path))
	}
	forms["to a file"] = func(t *testing.T, path string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path+".target", []byte("x"), 0o600))
		require.NoError(t, os.Symlink(filepath.Base(path)+".target", path))
	}

	return forms
}

// realForms are the shapes of a place that is not a link: a real folder, a real file and nothing at all.
func realForms() map[string]func(t *testing.T, path string) {
	return map[string]func(t *testing.T, path string){
		"real folder": func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.Mkdir(path, 0o700))
		},
		"real file": func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
		},
		"absent": func(t *testing.T, path string) { t.Helper() },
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

// assertRefusedAt runs a sandboxed step of an adapter that binds no place, and asserts that it did not start and that the note names the path as a link.
func assertRefusedAt(t *testing.T, r *sandboxRig, path string) {
	t.Helper()

	result, started := bindRun(t, r, nil, true)

	assert.False(t, started, "the agent must not start")
	assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
	assert.Contains(t, result.Note, "The step did not start. "+path+" is a link.")
	assert.Contains(t, result.Note, "Replace the link with a folder or remove it.")
}

// assertGitFolderRefusedAt runs a sandboxed step of an adapter that binds no place, and asserts that it did not start and that the note names the path as an
// entry to remove from the git folder.
func assertGitFolderRefusedAt(t *testing.T, r *sandboxRig, path string) {
	t.Helper()

	result, started := bindRun(t, r, nil, true)

	assert.False(t, started, "the agent must not start")
	assert.Equal(t, agent.OutcomeNotStarted, result.Outcome)
	assert.Contains(t, result.Note, "holds a link or a named pipe, so beehest runs no git there. Remove "+path)
	assert.Contains(t, result.Note, "The step did not start.")
}

// hooksPathRig is a rig whose global git config sets core.hooksPath to ci/hooks, a folder of the work folder.
func hooksPathRig(t *testing.T) *sandboxRig {
	t.Helper()

	global := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	r := newSandboxRig(t)
	runGit(t, r.work, "config", "--file", global, "core.hooksPath", "ci/hooks")

	return r
}

func TestSandboxPlan_AHookPlaceAtTheTopThatIsALinkOfAnyKindStopsTheStep(t *testing.T) {
	t.Parallel()

	for _, place := range topPlaces() {
		for form, plant := range linkForms() {
			t.Run(form+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				path := placeAt(t, r.work, place)
				plant(t, path)

				if form == "pair" && place == ".git/hooks" {
					folder, err := filepath.EvalSymlinks(filepath.Dir(path))
					require.NoError(t, err)
					assertGitFolderRefusedAt(t, r, filepath.Join(folder, ".b"))

					return
				}

				assertRefusedAt(t, r, path)
			})
		}
	}
}

func TestSandboxPlan_AHookPlaceBelowTheTopThatIsALinkOfAnyKindStopsTheStep(t *testing.T) {
	t.Parallel()

	for _, place := range nestedPlaces() {
		for form, plant := range linkForms() {
			t.Run(form+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				path := placeAt(t, r.work, place)
				plant(t, path)

				assertRefusedAt(t, r, path)
			})
		}
	}
}

func TestSandboxPlan_ANestedClaudeFolderThatLoopsStopsTheStepAtItsHooksPath(t *testing.T) {
	t.Parallel()

	for form, plant := range topForms() {
		t.Run(form, func(t *testing.T) {
			t.Parallel()

			r := newSandboxRig(t)
			plant(t, placeAt(t, r.work, "sub/.claude"))

			assertRefusedAt(t, r, filepath.Join(r.work, "sub/.claude/hooks"))
		})
	}
}

func TestSandboxPlan_TheHooksFolderOfTheGlobalConfigThatIsALinkOfAnyKindStopsTheStep(t *testing.T) { //nolint:paralleltest // t.Setenv sets the global git config for the process
	for form, plant := range linkForms() {
		t.Run(form, func(t *testing.T) {
			r := hooksPathRig(t)
			hooks := placeAt(t, r.work, "ci/hooks")
			plant(t, hooks)

			assertRefusedAt(t, r, hooks)
		})
	}

	for form, plant := range topForms() { //nolint:paralleltest // t.Setenv sets the global git config for the process
		t.Run("below a "+form+" loop", func(t *testing.T) {
			r := hooksPathRig(t)
			plant(t, placeAt(t, r.work, "ci"))

			assertRefusedAt(t, r, filepath.Join(r.work, "ci/hooks"))
		})
	}
}

func TestSandboxPlan_TheHooksFolderOfTheGlobalConfigThatIsARealFolderIsDenied(t *testing.T) { //nolint:paralleltest // t.Setenv sets the global git config for the process
	r := hooksPathRig(t)
	hooks := placeAt(t, r.work, "ci/hooks")
	require.NoError(t, os.Mkdir(hooks, 0o700))

	assert.Contains(t, topPlan(t, r).DenyWrite, hooks, "control: a hooks folder that is a real folder is denied")
}

func TestSandboxPlan_APlaceThatIsNotALinkStartsTheStepWithNoNote(t *testing.T) {
	t.Parallel()

	for _, place := range append(topPlaces(), nestedPlaces()...) {
		for form, plant := range realForms() {
			t.Run(form+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				result, started := bindRun(t, r, nil, true)

				assert.True(t, started, "the agent must start")
				assert.Empty(t, result.Note)
			})
		}
	}
}

func TestSandboxPlan_AStepWithNoSandboxStartsWithALinkAtEveryHookPlace(t *testing.T) {
	t.Parallel()

	for _, place := range []string{".husky", ".githooks", "sub/.husky", "sub/.githooks"} {
		for form, plant := range linkForms() {
			t.Run(form+" "+place, func(t *testing.T) {
				t.Parallel()

				r := newSandboxRig(t)
				plant(t, placeAt(t, r.work, place))

				result, started := bindRun(t, r, claudeBinds(), false)

				assert.True(t, started)
				assert.Empty(t, result.Note)
			})
		}
	}
}

func TestSandboxPlan_TheNoteNamesTheFirstLinkOnlyAndAFreshLaunchGetsTheSameNote(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	topForms()["self"](t, placeAt(t, r.work, ".husky"))
	topForms()["self"](t, placeAt(t, r.work, ".githooks"))

	resumed, started := bindRun(t, r, nil, true)

	require.False(t, started)

	req := request()
	req.Resume = ""
	req.Sandbox = &model.Sandbox{}

	fresh, err := r.f.agents.Run(t.Context(), req)
	require.NoError(t, err)

	assert.Equal(t, resumed.Note, fresh.Note, "a resume and a fresh launch read the same plan")
	assert.Contains(t, fresh.Note, filepath.Join(r.work, ".husky")+" is a link")
	assert.NotContains(t, fresh.Note, ".githooks")
	assert.Equal(t, 1, strings.Count(fresh.Note, "The step did not start"))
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

func TestSandboxPlan_ARealFolderAtThePlaceStaysInTheDenyLists(t *testing.T) {
	t.Parallel()

	for _, place := range append(topPlaces(), settingsPlaces()...) {
		t.Run(place, func(t *testing.T) {
			t.Parallel()

			r := newSandboxRig(t)
			require.NoError(t, os.Mkdir(placeAt(t, r.work, place), 0o700))

			plan := topPlan(t, r)

			assert.True(t, denyNames(topLists(plan), filepath.Join(r.work, place)), "a write there is denied")
			assert.Contains(t, plan.DenyWritePatterns, filepath.Join(r.work, ".claude/settings*.json"), "control: the settings glob stays whole")
		})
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

func TestSandboxPlan_ALoopThatIsNotAHookPlaceChangesNothingAtTheTop(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	require.NoError(t, os.Symlink("loop", filepath.Join(r.work, "loop")))

	plan := topPlan(t, r)

	assert.ElementsMatch(t, []string{filepath.Join(r.work, ".git"), filepath.Join(r.work, ".husky"), filepath.Join(r.work, ".githooks")}, plan.DenyWrite)
	assert.Equal(t, hookPatterns(r.work), plan.DenyWritePatterns)
}

func TestWriteLists_ALinkAtTheGitFolderStaysInTheListsAndIsNamed(t *testing.T) {
	t.Parallel()

	for form, plant := range linkForms() {
		if form == "to a file" {
			continue // a .git that is a file is the gitfile of a linked work tree, which writeDenies leaves out of the lists on purpose
		}

		t.Run(form, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			git := filepath.Join(dir, ".git")
			plant(t, git)

			paths, patterns := writeLists(dir, []string{git}, "", false, gitexec.NewRepositories(dir))

			assert.Equal(t, git, firstLink(paths, patterns))
			assert.Contains(t, paths, git, "the lists hold every path, with no omission")
			assert.Equal(t, hookPatterns(dir), patterns)
		})
	}

	t.Run("no link", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		git := filepath.Join(dir, ".git")
		require.NoError(t, os.Mkdir(git, 0o700))

		paths, patterns := writeLists(dir, []string{git}, "", false, gitexec.NewRepositories(dir))

		assert.Empty(t, firstLink(paths, patterns), "control: a real folder is no link")
	})
}

func TestFirstLink_FindsTheLinkThatTheHookPatternsListAsAnExactPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	husky := filepath.Join(dir, ".husky")

	assert.Empty(t, firstLink(hookPatterns(dir)), "control: no place is a link")

	require.NoError(t, os.Symlink("missing-target", husky))

	assert.Equal(t, husky, firstLink(hookPatterns(dir)), "the exact pattern names the link itself")
}
