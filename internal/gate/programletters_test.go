package gate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// letters holds letters outside ASCII. dash 0.5.13 in the C locale can change some of their bytes.
const letters = "ü-Á-€-Ł"

// dashGate is the local program gate of the item whose job runs in dash in the C locale.
func dashGate(t *testing.T, item string, printed *string) Gate {
	t.Helper()

	dash, err := exec.LookPath("dash")
	if err != nil {
		t.Skip("no dash on this machine")
	}

	env := []string{"PATH=" + localCleanPath, "HOME=" + t.TempDir(), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}

	return localProgramGate(t, item).WithProgramShell(func(ctx context.Context, _, root, command string) (string, int) {
		cmd := exec.CommandContext(ctx, dash, "-c", command) //nolint:gosec // the job text under test
		cmd.Dir, cmd.Env = root, env
		out, err := cmd.CombinedOutput()
		*printed += string(out)

		if err == nil {
			return string(out), 0
		}

		var exit *exec.ExitError

		require.ErrorAs(t, err, &exit, string(out))

		return string(out), exit.ExitCode()
	})
}

func TestRun_AGateProgramJobUnderDashKeepsALinkTargetWithLettersOutsideASCII(t *testing.T) {
	t.Parallel()

	item, request := localItem(t, programCase{
		files: map[string]string{"code.txt": "GOOD more\n"},
		moved: "ln -s 'tool-" + letters + "' scripts/named && git add scripts/named",
	})

	result, err := dashGate(t, item, new(string)).Run(context.Background(), request)

	require.NoError(t, err)
	require.True(t, result.Passed, result.Report)
}

func TestRun_AGateProgramJobUnderDashWorksInATemporaryFolderWithLettersOutsideASCII(t *testing.T) {
	item, request := localItem(t, programCase{files: map[string]string{"code.txt": "GOOD more\n"}})
	printed := ""
	g := dashGate(t, item, &printed)

	temp := filepath.Join(t.TempDir(), "t-"+letters)
	require.NoError(t, os.Mkdir(temp, 0o700))
	t.Setenv("TMPDIR", temp)

	result, err := g.Run(context.Background(), request)

	require.NoError(t, err)
	require.True(t, result.Passed, result.Report)
	// git warns, and goes on, when the name of its empty template folder is not that of a folder.
	require.NotContains(t, printed, "templates not found")
}

func TestRun_AGateProgramJobUnderDashKeepsALinkTargetThatEndsWithANewLine(t *testing.T) {
	t.Parallel()

	item, request := localItem(t, programCase{
		files: map[string]string{"code.txt": "GOOD more\n"},
		moved: "ln -s 'tool\n' scripts/named && git add scripts/named",
	})

	result, err := dashGate(t, item, new(string)).Run(context.Background(), request)

	require.NoError(t, err)
	require.True(t, result.Passed, result.Report)
}
