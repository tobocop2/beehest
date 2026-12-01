package program

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc"
)

// shellTimedOut is the code that the tests give Shell for a command that the limit killed.
const shellTimedOut = -2

func localSh(_, binary, dir string, timeout time.Duration) proc.Runner {
	return proc.ExecRunner{Binary: binary, Dir: dir, Timeout: timeout}
}

func TestShell_ReturnsTheOutputAndTheExitCodeOfTheCommandInTheFolder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	out, code := Programs{Local: localSh}.Shell(t.Context(), "p", dir, "pwd; echo err >&2; exit 3", time.Minute, shellTimedOut)

	assert.Equal(t, 3, code)
	assert.Contains(t, out, filepath.Base(dir), "the command ran in the folder")
	assert.Contains(t, out, "err", "the output holds stderr after stdout")
}

func TestShell_ALimitThatKillsTheCommandGivesTheTimedOutCodeAndAnExitOf124StaysAFailure(t *testing.T) {
	t.Parallel()

	started := time.Now()
	_, code := Programs{Local: localSh}.Shell(t.Context(), "p", t.TempDir(), "echo partial; exec sleep 30", 200*time.Millisecond, shellTimedOut)

	assert.Equal(t, shellTimedOut, code, "a real kill by the local runner")
	assert.Less(t, time.Since(started), 20*time.Second)

	_, own := Programs{Local: localSh}.Shell(t.Context(), "p", t.TempDir(), "exit 124", time.Minute, shellTimedOut)
	assert.Equal(t, 124, own, "a command that exits 124 on its own is a failure, not a timeout")
}

func TestShell_StartsNothingWhenTheDiskIsUnderTheFloor(t *testing.T) {
	t.Parallel()

	ran := filepath.Join(t.TempDir(), "ran")
	runs := Programs{Local: localSh, Disk: func(context.Context, string) error { return errFake }}

	out, code := runs.Shell(t.Context(), "p", t.TempDir(), "touch "+ran, time.Minute, shellTimedOut)

	require.Equal(t, 1, code)
	assert.Equal(t, errFake.Error()+"\n", out)
	assert.NoFileExists(t, ran, "the command did not start")
}
