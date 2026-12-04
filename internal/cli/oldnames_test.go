package cli_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
)

// homeWith makes a home folder that holds the given folders, and points HOME at it.
func homeWith(t *testing.T, rels ...string) string {
	t.Helper()

	home := t.TempDir()
	t.Setenv("HOME", home)

	for _, rel := range rels {
		require.NoError(t, os.MkdirAll(filepath.Join(home, rel), 0o700))
	}

	return home
}

// validConfigFolder is a config folder that check config accepts.
func validConfigFolder(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/p.star", offProject)

	return dir
}

func TestExecute_RefusesAnOldStateFolderThatStandsAloneBeforeTheCommandRuns(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeWith(t, ".config/beehest", ".local/state/beehave")

	code, stdout, stderr := runCheckConfig(t, map[string]string{})

	require.Equal(t, 1, code)
	require.Empty(t, stdout)
	require.Equal(t, "beehest: the state folder "+filepath.Join(home, ".local/state/beehave")+" is the folder of the old name beehave, and "+filepath.Join(home, ".local/state/beehest")+" does not exist. "+
		"Finish or cancel the open runs with the old build, and stop it. Run: mv "+filepath.Join(home, ".local/state/beehave")+" "+filepath.Join(home, ".local/state/beehest")+"\n", stderr)
	require.NoDirExists(t, filepath.Join(home, ".local/state/beehest"))
}

func TestExecute_TheConfigFlagOfTheCommandSwitchesTheOldConfigFolderCheckOff(t *testing.T) { //nolint:paralleltest // sets HOME
	homeWith(t, ".config/beehave", ".local/state/beehest")

	code, stdout, stderr := runCheckConfig(t, map[string]string{}, "--config", validConfigFolder(t))

	require.Equal(t, 0, code, stderr)
	require.Empty(t, stdout)
	require.Empty(t, stderr)
}

func TestExecute_WarnsOnceWhenTheOldAndTheNewFolderBothExistAndRunsTheCommand(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeWith(t, ".local/state/beehave", ".local/state/beehest")

	code, _, stderr := runCheckConfig(t, map[string]string{}, "--config", validConfigFolder(t))

	require.Equal(t, 0, code, "a warning changes no exit code")
	require.Equal(t, 1, strings.Count(stderr, "warning:"), stderr)
	require.Contains(t, stderr, "warning: the old state folder "+filepath.Join(home, ".local/state/beehave")+" still exists, and beehest ignores it. It uses "+filepath.Join(home, ".local/state/beehest")+".")
}

func TestExecute_ACommandWithNoConfigFlagIsCheckedForTheDefaultConfigFolder(t *testing.T) {
	home := homeWith(t, ".config/beehave", ".local/state/beehest")
	t.Setenv("HOME", home)

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"workflow", "stubs", "--out", t.TempDir()}, cli.BuildInfo{Version: "x"}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 1, code)
	require.Contains(t, stderr.String(), "the config folder "+filepath.Join(home, ".config/beehave"))
}

func TestExecute_TheHelpCommandAndTheHookCommandPassWithoutTheOldNameCheck(t *testing.T) { //nolint:paralleltest // sets HOME
	home := homeWith(t, ".config/beehave", ".local/state/beehave")
	env := map[string]string{"BEEHAVE_AGENTS_MAX_RUN_BUDGET_USD": "5"}

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"help"}, cli.BuildInfo{Version: "x"}, env, &stdout, &stderr)
	require.Equal(t, 0, code, stderr.String())
	require.NotEmpty(t, stdout.String())
	require.NotContains(t, stderr.String(), "beehave")

	stderr.Reset()

	// An unknown agent ends the hook with exit code 2, the block of the agent CLI. A refusal of the check would end with exit code 1.
	code = cli.Execute(context.Background(), []string{"check", "command", "--agent", "no-such-agent"}, cli.BuildInfo{Version: "x"}, env, &stdout, &stderr)
	require.Equal(t, 2, code, stderr.String())
	require.NotContains(t, stderr.String(), filepath.Join(home, ".config/beehave"))
	require.NotContains(t, stderr.String(), "BEEHAVE_")
}

func TestExecute_TheCompletionCommandsPassWithoutTheOldNameCheck(t *testing.T) { //nolint:paralleltest // sets HOME
	tests := []struct {
		name string
		args []string
	}{
		{"completion_script", []string{"completion", "bash"}},
		{"completion_request", []string{"__complete", "check", ""}},
		{"completion_request_without_descriptions", []string{"__completeNoDesc", "check", ""}},
	}

	for _, tc := range tests { //nolint:paralleltest // sets HOME
		t.Run(tc.name, func(t *testing.T) {
			homeWith(t, ".config/beehave", ".local/state/beehave")
			env := map[string]string{"BEEHAVE_AGENTS_MAX_RUN_BUDGET_USD": "5"}

			var stdout, stderr bytes.Buffer

			code := cli.Execute(context.Background(), tc.args, cli.BuildInfo{Version: "x"}, env, &stdout, &stderr)

			require.Equal(t, 0, code, stderr.String())
			require.NotEmpty(t, stdout.String())
			require.NotContains(t, strings.ToLower(stderr.String()), "beehave", "shell completion prints no refusal")
		})
	}
}

func TestExecute_TheCompletionCommandsPassWithoutTheWarningWhenTheOldAndTheNewFolderBothExist(t *testing.T) { //nolint:paralleltest // sets HOME
	homeWith(t, ".local/state/beehave", ".local/state/beehest")

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"__complete", "check", ""}, cli.BuildInfo{Version: "x"}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 0, code, stderr.String())
	require.NotContains(t, stderr.String(), "warning:", "shell completion prints no warning")
}

func TestExecute_RefusesAnOldVariableThatStandsAlone(t *testing.T) { //nolint:paralleltest // sets HOME
	homeWith(t, ".local/state/beehest")

	code, stdout, stderr := runCheckConfig(t, map[string]string{"BEEHAVE_AGENTS_MAX_RUN_BUDGET_USD": "5"}, "--config", validConfigFolder(t))

	require.Equal(t, 1, code)
	require.Empty(t, stdout)
	require.Equal(t, "beehest: BEEHAVE_AGENTS_MAX_RUN_BUDGET_USD is set, and beehest reads BEEHEST_AGENTS_MAX_RUN_BUDGET_USD now. "+
		"Set BEEHEST_AGENTS_MAX_RUN_BUDGET_USD to the same value and unset BEEHAVE_AGENTS_MAX_RUN_BUDGET_USD.\n", stderr)
}
