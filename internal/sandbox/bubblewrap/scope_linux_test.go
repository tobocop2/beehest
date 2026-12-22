//go:build linux

package bubblewrap_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

// fakeSystemdRun logs its arguments, one call to a line of the file run.log beside it, and runs the command after "--".
const fakeSystemdRun = `#!/bin/sh
echo "$@" >> "$(dirname "$0")/run.log"
while [ "$1" != "--" ]; do shift; done
shift
exec "$@"
`

// scopeTools puts a fake systemd-run first on PATH and returns the file where it logs its calls.
func scopeTools(t *testing.T, script string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "systemd-run"), script))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin:/bin")

	return filepath.Join(dir, "run.log")
}

func TestEnforcer_StartPutsTheChildInTheScopeOfTheCommand(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	runLog := scopeTools(t, fakeSystemdRun)
	dir := installed(t, fakeBwrap)

	var out bytes.Buffer

	child, err := bubblewrap.New(dir).Start(t.Context(), sandbox.Plan{}, 0, sandbox.Command{
		Argv: []string{"/bin/sh", "-c", `echo "$MARK"`}, Env: append(shell(), "MARK=kept"), Stdout: &out, Scope: "p2e-bwrap",
	})
	require.NoError(t, err)
	require.NoError(t, child.Wait())

	assert.Equal(t, "kept\n", out.String(), "the command runs and gets its environment through the scope")

	raw, err := os.ReadFile(runLog) //nolint:gosec // a path the test made
	require.NoError(t, err)

	calls := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Len(t, calls, 2, "a probe, then the scope of the child")
	assert.Contains(t, calls[1], "--unit=p2e-bwrap ")
	assert.Contains(t, calls[1], "-- /usr/bin/env -i PATH=/usr/bin:/bin MARK=kept "+filepath.Join(dir, bubblewrap.Program)+" --ro-bind / / ",
		"the scope is the outermost process: it holds bubblewrap, and bubblewrap holds the command")
}

func TestEnforcer_TheStartOfACommandInAScopeIsNotedWithTheScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	scopeTools(t, fakeSystemdRun)

	var noted []string

	ctx := proc.WithStarted(t.Context(), func(_ int, scope string) { noted = append(noted, scope) })
	_, err := bubblewrap.New(installed(t, fakeBwrap)).Run(ctx, sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"true"}, Env: shell(), Scope: "p2e-bwrap-noted"})

	require.NoError(t, err)
	assert.Equal(t, []string{"p2e-bwrap-noted"}, noted)
}

func TestEnforcer_StartWithNoScopeStartsNoScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	runLog := scopeTools(t, fakeSystemdRun)
	dir := installed(t, fakeBwrap)

	child, err := bubblewrap.New(dir).Start(t.Context(), sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"true"}, Env: shell()})
	require.NoError(t, err)
	require.NoError(t, child.Wait())

	assert.NoFileExists(t, runLog)
}

func TestEnforcer_AScopeThatCannotStartMeansBubblewrapDoesNotRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	scopeTools(t, "#!/bin/sh\necho 'Failed to connect to bus: No medium found' >&2\nexit 1\n")
	dir := installed(t, fakeBwrap)
	work := t.TempDir()
	marker := filepath.Join(work, "ran")

	_, err := bubblewrap.New(dir).Start(t.Context(), sandbox.Plan{}, 0, sandbox.Command{
		Argv: []string{"/bin/sh", "-c", "touch " + marker}, Env: shell(), Scope: "p2e-bwrap-refused",
	})

	require.ErrorContains(t, err, "the step needs a systemd user scope")
	assert.NoFileExists(t, marker, "the command does not run outside the scope")
	assert.NoFileExists(t, filepath.Join(dir, "args"), "bubblewrap did not start")
}
