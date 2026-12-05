package gemini_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
)

const launchSettingsPath = ".gemini/settings.json"

// launchSettings is the settings file of a launch, as Gemini reads it.
type launchSettings struct {
	Hooks struct {
		BeforeTool []struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"BeforeTool"`
	} `json:"hooks"`
	HooksConfig struct {
		Enabled bool `json:"enabled"`
	} `json:"hooksConfig"`
}

// hookOf returns the command of the one BeforeTool hook in the settings file of a launch.
func hookOf(t *testing.T, launch agent.Launch) string {
	t.Helper()

	raw, ok := launch.LoginFiles[launchSettingsPath]
	require.True(t, ok, "the launch writes the settings file into the private config folder")

	var parsed launchSettings

	require.NoError(t, json.Unmarshal([]byte(raw), &parsed))
	require.True(t, parsed.HooksConfig.Enabled, "the file switches the hooks on over a setting of the owner")
	require.Len(t, parsed.Hooks.BeforeTool, 1)
	assert.Equal(t, "run_shell_command", parsed.Hooks.BeforeTool[0].Matcher)
	require.Len(t, parsed.Hooks.BeforeTool[0].Hooks, 1)
	assert.Equal(t, "command", parsed.Hooks.BeforeTool[0].Hooks[0].Type)
	assert.Equal(t, 300000, parsed.Hooks.BeforeTool[0].Hooks[0].Timeout, "the default of 60000 ms lets a slow machine time the hook out, and a timed out hook lets the call run")

	return parsed.Hooks.BeforeTool[0].Hooks[0].Command
}

// runShellHook runs the hook command as Gemini does, with the event on stdin, and returns the exit code, stdout and stderr.
func runShellHook(t *testing.T, command string) (int, string, string) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "sh", "-c", command) //nolint:gosec // a test runs the hook command of its own launch
	cmd.Stdin = strings.NewReader(`{"tool_name":"run_shell_command"}`)

	var stdout, stderr bytes.Buffer

	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	code := 0

	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError

		require.ErrorAs(t, err, &exit)

		code = exit.ExitCode()
	}

	return code, stdout.String(), stderr.String()
}

func TestGuard_WritesTheSettingsFileIntoThePrivateConfigFolderAndSetsNoSystemSettingsPath(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	launch := gemini.New().Guard("beehest check command --agent gemini", runDir, nil, nil)

	command := hookOf(t, launch)

	assert.True(t, launch.Hooked)
	assert.True(t, launch.LoadedOnCall, "the hook runs for a shell call only")
	assert.Len(t, launch.LoginFiles, 1, "the private config folder holds the settings file of the hook and nothing else of the launch")
	assert.Empty(t, launch.Files, "no file of the launch sits in the run folder, where a system settings file would be")
	assert.Contains(t, command, "beehest check command --agent gemini")
	assert.Contains(t, command, filepath.Join(runDir, "beehest-guard-ledger"))
	assert.NotContains(t, launch.Env, "GEMINI_CLI_SYSTEM_SETTINGS_PATH", "Gemini skips a system settings file that root does not own")
	assert.Equal(t, "true", launch.Env["GEMINI_CLI_TRUST_WORKSPACE"])
	assert.Equal(t, "false", launch.Env["GEMINI_SANDBOX"])
	assert.Equal(t, []string{"--extensions", "none"}, launch.Args)
	assert.Equal(t, "beehest-guard-ledger", launch.Ledger)
	assert.Empty(t, launch.Loaded, "the ledger is the proof of the load")
}

func TestGuard_WithNoCommandAddsNoHook(t *testing.T) {
	t.Parallel()

	launch := gemini.New().Guard("", t.TempDir(), nil, nil)

	assert.False(t, launch.Hooked)
	assert.False(t, launch.LoadedOnCall)
	assert.Empty(t, launch.Files)
	assert.Empty(t, launch.LoginFiles, "a step with no guard keeps the config folder of the runner")
	assert.Empty(t, launch.Env)
	assert.Empty(t, launch.Args)
	assert.Empty(t, launch.Ledger)
}

func TestGuard_OpensEachFolderOfAnOutputFileOnceWithOrWithoutACommand(t *testing.T) {
	t.Parallel()

	write := []string{"/out/b/one.json", "/out/a/two.json", "/out/b/three.json"}
	want := []string{"--include-directories", "/out/a", "--include-directories", "/out/b"}

	assert.Equal(t, want, gemini.New().Guard("", t.TempDir(), write, nil).Args)
	assert.Equal(t, append(want, "--extensions", "none"), gemini.New().Guard("beehest check command", t.TempDir(), write, nil).Args)
}

func TestSandbox_IsTheLaunchOfTheGuard(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	adapter := gemini.New()

	assert.Equal(t, adapter.Guard("beehest check command", runDir, []string{"/out/a"}, nil), adapter.Sandbox(agent.SandboxPlan{}, "beehest check command", runDir, []string{"/out/a"}, nil))
}

func TestGuard_TheHookRefusesWhateverTheGuardCommandDoes(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		guard   string
		code    int
		message string
	}{
		"refused":         {guard: "cat >/dev/null; echo 'bulk-staging: git add -A' >&2; exit 2", code: 2, message: "bulk-staging: git add -A"},
		"allowed":         {guard: "cat >/dev/null", code: 0},
		"allowed_noisy":   {guard: "cat >/dev/null; echo noise; echo noise >&2", code: 0},
		"exit_1":          {guard: "cat >/dev/null; exit 1", code: 2, message: "beehest guard:"},
		"crash_exit_139":  {guard: "cat >/dev/null; exit 139", code: 2, message: "beehest guard:"},
		"no_text_exit_2":  {guard: "cat >/dev/null; exit 2", code: 2, message: "beehest guard:"},
		"missing_program": {guard: "/nonexistent/beehest check command", code: 2, message: "beehest guard:"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			runDir := t.TempDir()
			code, stdout, stderr := runShellHook(t, hookOf(t, gemini.New().Guard(tc.guard, runDir, nil, nil)))

			assert.Equal(t, tc.code, code)
			assert.Empty(t, stdout, "Gemini reads stdout as JSON first")

			if tc.code == 2 {
				assert.Contains(t, stderr, tc.message)
				assert.False(t, json.Valid([]byte(strings.TrimSpace(stderr))), "a text that is JSON is an answer, and an answer with no decision allows the call")
			}
		})
	}
}

func TestGuard_TheHookPassesOnlyTheStderrTextOfARefusingGuardAndDropsItsStdout(t *testing.T) {
	t.Parallel()

	guard := `cat >/dev/null; echo '{"decision":"allow"}'; echo 'bulk-staging: git add -A' >&2; exit 2`
	code, stdout, stderr := runShellHook(t, hookOf(t, gemini.New().Guard(guard, t.TempDir(), nil, nil)))

	assert.Equal(t, 2, code)
	assert.Empty(t, stdout, "a JSON answer on stdout would allow the call")
	assert.Equal(t, "bulk-staging: git add -A\n", stderr, "the text arrives alone: it is captured from stderr, and the stdout of the guard is not part of it")
}

func TestGuard_TheHookWritesStartBeforeTheGuardAndDecidedAfterItForEveryEndOfTheGuard(t *testing.T) {
	t.Parallel()

	for name, guard := range map[string]string{
		"allowed": "cat >/dev/null", "refused": "cat >/dev/null; echo no >&2; exit 2", "exit_1": "exit 1", "no_text_exit_2": "exit 2", "missing_program": "/nonexistent/beehest check command",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			runDir := t.TempDir()
			runShellHook(t, hookOf(t, gemini.New().Guard(guard, runDir, nil, nil)))

			ledger, err := os.ReadFile(filepath.Join(runDir, "beehest-guard-ledger"))
			require.NoError(t, err)
			assert.Equal(t, "start\ndecided\n", string(ledger))
		})
	}
}

func TestGuard_TheHookThatDiesInTheGuardLeavesStartWithNoDecided(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	code, _, _ := runShellHook(t, hookOf(t, gemini.New().Guard("kill -9 $$", runDir, nil, nil)))

	ledger, err := os.ReadFile(filepath.Join(runDir, "beehest-guard-ledger"))
	require.NoError(t, err)
	assert.NotEqual(t, 0, code, "the shell of the hook ended by a signal")
	assert.Equal(t, "start\n", string(ledger), "a hook that started and never decided is a dropped hook")
}

func TestGuard_TheHookPassesTheEventToTheGuardCommand(t *testing.T) {
	t.Parallel()

	runDir := t.TempDir()
	code, _, stderr := runShellHook(t, hookOf(t, gemini.New().Guard("cat >&2; exit 2", runDir, nil, nil)))

	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, `"tool_name":"run_shell_command"`)
}
