package program

import (
	"context"
	"errors"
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

// fixedResult is a runner that runs nothing and gives the result it holds.
type fixedResult model.CommandResult

func (r fixedResult) Run(context.Context, []string) model.CommandResult {
	return model.CommandResult(r)
}

func TestShell_ASetupFailureIsInTheOutputAndKeepsTheExitCode(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		result model.CommandResult
		out    string
		code   int
	}{
		"after output with no newline": {model.CommandResult{Stdout: "ran", SetupErr: errFake}, "ran\n# beehest: " + errFake.Error() + "\n", 0},
		"after a full line":            {model.CommandResult{Stdout: "ran\n", ExitCode: 3, SetupErr: errFake}, "ran\n# beehest: " + errFake.Error() + "\n", 3},
		"with no output":               {model.CommandResult{ExitCode: proc.ExitCapFailed, SetupErr: errFake}, "# beehest: " + errFake.Error() + "\n", proc.ExitCapFailed},
		"after a timeout":              {model.CommandResult{Stdout: "half\n", TimedOut: true, SetupErr: errFake}, "half\n# beehest: " + errFake.Error() + "\n", model.ExitTimedOut},
		"with a failure of two lines":  {model.CommandResult{SetupErr: errors.Join(errFake, errFake)}, "# beehest: " + errFake.Error() + "\n# " + errFake.Error() + "\n", 0},
		"none":                         {model.CommandResult{Stdout: "ran", ExitCode: 1}, "ran", 1},
	} {
		runs := Programs{Local: func(string, string, string, time.Duration) proc.Runner { return fixedResult(tc.result) }}

		out, code := runs.Shell(t.Context(), "p", "/tree", "true", time.Minute)

		assert.Equal(t, tc.out, out, name)
		assert.Equal(t, tc.code, code, name)
	}
}

func TestShell_GivesTheContextWhatTheCommandPrinted(t *testing.T) {
	t.Parallel()

	ctx, kept := model.KeepPrinted(t.Context())

	_, code := Programs{Local: localSh}.Shell(ctx, "p", t.TempDir(), "echo out; echo err >&2; exit 3", time.Minute)

	assert.Equal(t, 3, code)
	assert.Equal(t, "out\nerr\n", kept.Text())
}
