package codex_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/exectest"
)

const testGuardCommand = "beehest check command --agent codex"

func TestGuard_AddsOneBlockingHookOnTheShellToolAndClosesTheOtherHooks(t *testing.T) {
	t.Parallel()

	launch := codex.New().Guard(testGuardCommand, "/run", nil, nil)

	assert.True(t, launch.Hooked)
	assert.Equal(t, "beehest-guard-loaded", launch.Loaded)
	assert.True(t, launch.LoadedOnCall, "the hook runs for a shell call, so the marker exists only after one")
	assert.Equal(t, []string{
		"--ignore-user-config", "--ignore-rules", "--dangerously-bypass-hook-trust",
		"-c", `hooks.PreToolUse=[{matcher="Bash",hooks=[{type="command",command="touch /run/beehest-guard-loaded \u0026\u0026 ` + testGuardCommand +
			`",timeout=60,onFailure="block"}]}]`,
	}, launch.Args)
	assert.Empty(t, launch.Env)
	assert.Empty(t, launch.Files)
	assert.NotContains(t, launch.Args, "--trust")
}

func TestGuard_WithNoCommandAddsNoHookAndOpensTheFolderOfEachOutputFileOnce(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Launch{}, codex.New().Guard("", "/run", nil, []string{"/skill"}))

	launch := codex.New().Guard("", "/run", []string{"/out/b/x.json", "/out/a/y.json", "/out/b/z.json"}, nil)

	assert.Equal(t, []string{"--add-dir", "/out/a", "--add-dir", "/out/b"}, launch.Args)
	assert.False(t, launch.Hooked)
}

func TestGuard_AGuardedLaunchOpensTheOutputFolderToo(t *testing.T) {
	t.Parallel()

	launch := codex.New().Guard(testGuardCommand, "/run", []string{"/out/a/y.json"}, nil)

	assert.Equal(t, []string{"--add-dir", "/out/a"}, launch.Args[:2])
	assert.True(t, launch.Hooked)
}

func TestSandbox_ReturnsTheLaunchOfTheGuard(t *testing.T) {
	t.Parallel()

	adapter := codex.New()

	assert.Equal(t, adapter.Guard(testGuardCommand, "/run", nil, nil), adapter.Sandbox(agent.SandboxPlan{}, testGuardCommand, "/run", nil, nil))
	assert.Equal(t, agent.Launch{}, adapter.Sandbox(agent.SandboxPlan{}, "", "/run", nil, nil))
}

// hookCommand returns the command of the hook in the -c argument of the launch. The TOML string of the argument is a JSON string.
func hookCommand(t *testing.T, launch agent.Launch) string {
	t.Helper()

	found := regexp.MustCompile(`command=("(?:[^"\\]|\\.)*")`).FindStringSubmatch(launch.Args[len(launch.Args)-1])
	require.Len(t, found, 2)

	var command string

	require.NoError(t, json.Unmarshal([]byte(found[1]), &command))

	return command
}

// runHook runs the hook command of a launch for runDir with a fake guard and returns the exit code of the hook.
func runHook(t *testing.T, runDir, guardBody string) int {
	t.Helper()

	guard := filepath.Join(t.TempDir(), "guard it.sh")
	require.NoError(t, exectest.Write(guard, "#!/bin/sh\n"+guardBody+"\n"))

	command := hookCommand(t, codex.New().Guard("'"+guard+"'", runDir, nil, nil))
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", command) //nolint:gosec // the hook command of this test, run on temporary folders
	cmd.Stdin = strings.NewReader("event")
	err := cmd.Run()

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}

	require.NoError(t, err)

	return 0
}

func TestGuard_TheHookCreatesTheMarkerThenRunsTheGuardWithTheEventOnStdinAndKeepsItsExitCode(t *testing.T) {
	t.Parallel()

	for code, body := range map[int]string{0: "cat > /dev/null", 2: "cat > /dev/null; exit 2"} {
		runDir := filepath.Join(t.TempDir(), "run dir with 'quote'")
		require.NoError(t, os.Mkdir(runDir, 0o700))

		assert.Equal(t, code, runHook(t, runDir, body))
		assert.FileExists(t, filepath.Join(runDir, "beehest-guard-loaded"))
	}
}

func TestGuard_TheHookFailsWhenItCannotCreateTheMarkerAndDoesNotRunTheGuard(t *testing.T) {
	t.Parallel()

	runDir := filepath.Join(t.TempDir(), "missing")
	ran := filepath.Join(t.TempDir(), "ran")

	assert.NotZero(t, runHook(t, runDir, "touch '"+ran+"'"))
	assert.NoFileExists(t, ran)
}
