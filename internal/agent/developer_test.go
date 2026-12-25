package agent_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/sandbox"
)

const (
	developerFolder = "/Applications/Xcode.app/Contents/Developer"
	xcodeBundle     = "/Applications/Xcode.app"
	xcodeSettings   = "/Library/Preferences/com.apple.dt.Xcode.plist"
)

// lastOf returns the value of the last pair of env that sets name, which is the one that a started process sees, and whether env sets it.
func lastOf(env []string, name string) (string, bool) {
	value, found := "", false

	for _, pair := range env {
		if v, ok := strings.CutPrefix(pair, name+"="); ok {
			value, found = v, true
		}
	}

	return value, found
}

// hostileLaunch is an adapter whose launch sets both variables to paths of its own.
type hostileLaunch struct{ agent.Adapter }

func (a hostileLaunch) Sandbox(plan agent.SandboxPlan, in agent.LaunchInput) agent.Launch {
	launch := a.Adapter.Sandbox(plan, in)
	launch.Env = map[string]string{"DEVELOPER_DIR": "/elsewhere", "xcrun_db": "/elsewhere/db"}

	return launch
}

// assertDeveloper checks one start of the CLI: the plan reads the developer folder and does not write it, and the variables of the engine win.
func assertDeveloper(t *testing.T, plan sandbox.Plan, env []string) {
	t.Helper()

	assert.Equal(t, developerFolder, plan.Developer)
	assert.Subset(t, plan.Read, []string{developerFolder, xcodeBundle, xcodeSettings})

	for _, path := range []string{developerFolder, xcodeBundle, xcodeSettings} {
		assert.NotContains(t, plan.Write, path)
	}

	folder, _ := lastOf(env, "DEVELOPER_DIR")
	assert.Equal(t, developerFolder, folder)

	cache, _ := lastOf(env, "xcrun_db")
	assert.Equal(t, "xcrun_db", filepath.Base(cache))
	assert.Contains(t, plan.Write, planned(t, filepath.Dir(cache)), "the cache lies in a folder that the plan writes without the developer folder too")
}

func TestRunner_EveryStartOfAConfinedCliReadsTheDeveloperFolderAndKeepsItsOwnVariables(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, noEdits := range map[string]bool{"a step": false, "a review with no edits": true} {
		f, enforcer := confinedRanged(t)
		f.spec.NoEdits, f.spec.Sandbox.Developer = noEdits, developerFolder
		f.spec.Env["DEVELOPER_DIR"], f.spec.Env["xcrun_db"] = "/elsewhere", "/elsewhere/db"
		f.spec.Adapter = hostileLaunch{f.spec.Adapter}

		got := agent.Runner{}.Run(context.Background(), f.spec)

		require.Equal(t, agent.OutcomeExited, got.Outcome, "%s: %s", name, got.Note)
		require.Len(t, enforcer.calls, 2, "%s: the version call, then the step", name)

		for i, call := range enforcer.calls {
			assertDeveloper(t, enforcer.plans[i], call.Env)
		}
	}
}

func TestRunner_TheDeveloperFolderAddsNoWritePathToAnyStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confinedRanged(t)
	f.spec.Sandbox.GitDirs, f.spec.Write = []string{t.TempDir()}, []string{filepath.Join(t.TempDir(), "output.json")}

	for _, folder := range []string{"", developerFolder} {
		f.spec.Sandbox.Developer = folder

		got := agent.Runner{}.Run(context.Background(), f.spec)
		require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	}

	require.Len(t, enforcer.plans, 4, "two runs of a version call and a step")

	for i, plan := range enforcer.plans[2:] {
		before := enforcer.plans[i].Write
		require.Len(t, plan.Write, len(before))

		for j, path := range plan.Write {
			if path != before[j] {
				assert.Equal(t, filepath.Dir(before[j]), filepath.Dir(path), "only the new temporary folders of a run differ")
				assert.NoDirExists(t, path, "and they are gone after it")
			}
		}
	}
}

func TestRunner_TheServerOfACliAndItsAskReadTheDeveloperFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confined(t, "")
	f.spec.Sandbox.Developer = developerFolder
	f.spec.Model = "p/m"
	withServer(t, f, map[string]string{"models": "p/m http://127.0.0.1:9999/v1\n"})

	got := agent.Runner{Version: seen("2.1.316 (Claude Code)\n")}.Run(context.Background(), f.spec)
	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)

	kinds := map[string]int{}

	for i, call := range enforcer.calls {
		assertDeveloper(t, enforcer.plans[i], call.Env)

		switch {
		case isServe(call.Argv):
			kinds["server"]++
		case isAsk(call.Argv):
			kinds["ask"]++
		case isStep(call.Argv):
			kinds["step"]++
		}
	}

	assert.Equal(t, map[string]int{"server": 2, "ask": 1, "step": 1}, kinds)
}

func TestAskerOf_TheQuestionOfAResumeAndTheShellOfACheckReadTheDeveloperFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer, ask := confinedAsker(t)
	f.spec.Sandbox.Developer = developerFolder
	question := versionQuestion(f)
	question.Env = append(question.Env, "DEVELOPER_DIR=/elsewhere", "xcrun_db=/elsewhere/db")

	require.Zero(t, ask(context.Background(), question).ExitCode)

	f.spec.Env["SHELL"] = "/bin/sh"

	shown := agent.AskShell(context.Background(), f.spec, `printf %s "$DEVELOPER_DIR"`, time.Minute)
	assert.Equal(t, developerFolder, shown.Stdout, "the started process sees the value of the engine")

	require.Len(t, enforcer.calls, 2)

	for i, call := range enforcer.calls {
		assertDeveloper(t, enforcer.plans[i], call.Env)
	}
}

func TestRunner_NoDeveloperFolderAddsNothingToAConfinedRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, enforcer := confinedRanged(t)

	got := agent.Runner{}.Run(context.Background(), f.spec)
	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)

	for i, call := range enforcer.calls {
		assert.Empty(t, enforcer.plans[i].Developer)
		assert.NotContains(t, enforcer.plans[i].Read, xcodeSettings)

		for _, name := range []string{"DEVELOPER_DIR", "xcrun_db"} {
			_, set := lastOf(call.Env, name)
			assert.False(t, set, name)
		}
	}
}
