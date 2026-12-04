package program

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

func localSh(_, binary, dir string, timeout time.Duration) proc.Runner {
	return proc.ExecRunner{Binary: binary, Dir: dir, Timeout: timeout}
}

func TestShell_ReturnsTheOutputAndTheExitCodeOfTheCommandInTheFolder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	out, code := Programs{Local: localSh}.Shell(t.Context(), "p", dir, "pwd; echo err >&2; exit 3", time.Minute)

	assert.Equal(t, 3, code)
	assert.Contains(t, out, filepath.Base(dir), "the command ran in the folder")
	assert.Contains(t, out, "err", "the output holds stderr after stdout")
}

func TestShell_ACommandThatTheLimitKillsGivesTheSharedTimeoutCodeWithNoCodeFromTheCaller(t *testing.T) {
	t.Parallel()

	_, code := Programs{Local: localSh}.Shell(t.Context(), "p", t.TempDir(), "exec sleep 30", 200*time.Millisecond)

	assert.Equal(t, model.ExitTimedOut, code)
}

func TestShell_ALimitThatKillsTheCommandGivesTheTimedOutCodeAndAnExitOf124StaysAFailure(t *testing.T) {
	t.Parallel()

	started := time.Now()
	_, code := Programs{Local: localSh}.Shell(t.Context(), "p", t.TempDir(), "echo partial; exec sleep 30", 200*time.Millisecond)

	assert.Equal(t, model.ExitTimedOut, code, "a real kill by the local runner")
	assert.Less(t, time.Since(started), 20*time.Second)

	_, own := Programs{Local: localSh}.Shell(t.Context(), "p", t.TempDir(), "exit 124", time.Minute)
	assert.Equal(t, 124, own, "a command that exits 124 on its own is a failure, not a timeout")
}

func TestShell_StartsNothingWhenTheDiskIsUnderTheFloor(t *testing.T) {
	t.Parallel()

	ran := filepath.Join(t.TempDir(), "ran")
	runs := Programs{Local: localSh, Disk: func(context.Context, string) error { return errFake }}

	out, code := runs.Shell(t.Context(), "p", t.TempDir(), "touch "+ran, time.Minute)

	require.Equal(t, 1, code)
	assert.Equal(t, errFake.Error()+"\n", out)
	assert.NoFileExists(t, ran, "the command did not start")
}
