//go:build linux

package landlock

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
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
	stub := specStub(t)
	plan := sandbox.Plan{Read: sandbox.SystemRead()}

	var out bytes.Buffer

	cmd := sandbox.Command{Argv: []string{"/bin/echo", "words"}, Env: []string{"PATH=/usr/bin:/bin", "MARK=kept"}, Stdout: &out, Scope: "p2e-landlock"}

	child, err := asHelper(New(), stub).Start(t.Context(), plan, 0, cmd)
	require.NoError(t, err)
	require.NoError(t, child.Wait())

	args, raw, found := strings.Cut(out.String(), "\n")
	require.True(t, found)
	assert.Equal(t, helperArg, args, "the helper starts as the child of the scope")

	var got spec
	require.NoError(t, json.Unmarshal([]byte(raw), &got), "the spec reaches the helper on its descriptor through the scope")
	assert.Equal(t, spec{Plan: plan, Argv: cmd.Argv, Env: cmd.Env}, got)

	data, err := os.ReadFile(runLog) //nolint:gosec // a path the test made
	require.NoError(t, err)

	calls := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, calls, 2, "a probe, then the scope of the helper")
	assert.Contains(t, calls[1], "--unit=p2e-landlock ")
	assert.Contains(t, calls[1], "-- /usr/bin/env -i "+stub+" "+helperArg, "the scope is the outermost process: it holds the helper, and the helper becomes the command")
}

func TestEnforcer_TheStartOfACommandInAScopeIsNotedWithTheScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	scopeTools(t, fakeSystemdRun)

	var (
		noted []string
		out   bytes.Buffer
	)

	ctx := proc.WithStarted(t.Context(), func(_ int, scope string) { noted = append(noted, scope) })
	_, err := asHelper(New(), specStub(t)).Run(ctx, sandbox.Plan{Read: sandbox.SystemRead()}, 0, sandbox.Command{Argv: []string{"true"}, Stdout: &out, Scope: "p2e-landlock-noted"})

	require.NoError(t, err)
	assert.Equal(t, []string{"p2e-landlock-noted"}, noted)
}

func TestEnforcer_StartWithNoScopeStartsNoScope(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	runLog := scopeTools(t, fakeSystemdRun)

	var out bytes.Buffer

	child, err := asHelper(New(), specStub(t)).Start(t.Context(), sandbox.Plan{Read: sandbox.SystemRead()}, 0, sandbox.Command{Argv: []string{"true"}, Stdout: &out})
	require.NoError(t, err)
	require.NoError(t, child.Wait())

	assert.NoFileExists(t, runLog)
}

func TestEnforcer_AScopeThatCannotStartMeansTheHelperDoesNotRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	scopeTools(t, "#!/bin/sh\necho 'Failed to connect to bus: No medium found' >&2\nexit 1\n")

	var out bytes.Buffer

	_, err := asHelper(New(), specStub(t)).Start(t.Context(), sandbox.Plan{Read: sandbox.SystemRead()}, 0, sandbox.Command{Argv: []string{"true"}, Stdout: &out, Scope: "p2e-landlock-refused"})

	require.ErrorContains(t, err, "the step needs a systemd user scope")
	assert.Empty(t, out.String(), "the helper did not run")
}
