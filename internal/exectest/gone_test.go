package exectest_test

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

const (
	// loopArg makes the test binary start one loop that waits for the file of the next argument, and wait for the end of the loop.
	loopArg = "--run-loop"

	// goneWait is far longer than a loop or a stand-in server needs to see that its test process is gone.
	goneWait = time.Minute
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == loopArg {
		_ = runLoop(os.Args[2], os.Stdout) //nolint:errcheck // the test that started this process kills it, or reads its output

		return
	}

	m.Run()
}

// runLoop runs a shell that prints one line and then waits for the file release.
func runLoop(release string, out io.Writer) error {
	loop := exec.Command("sh", "-c", "echo loops; "+exectest.LoopUntil(`test -e "$0"`), release) //nolint:gosec,noctx // the loop must outlive the kill of its parent
	loop.Stdout = out

	return loop.Run()
}

// requireEnds fails the test when a process still holds the write end of the pipe out after goneWait.
func requireEnds(t *testing.T, out io.Reader, msg string) {
	t.Helper()

	ended := make(chan error, 1)

	go func() {
		_, err := io.Copy(io.Discard, out)
		ended <- err
	}()

	select {
	case err := <-ended:
		require.NoError(t, err)
	case <-time.After(goneWait):
		require.Fail(t, msg)
	}
}

// The loop holds the write end of the output pipe of the killed test binary, so the pipe ends only when the loop ends. A killed process stays in the process
// table until its parent reads its end, as "go test" does for a test binary, so the test reads it first.
func TestLoopUntil_EndsWhenItsTestBinaryIsKilledInTheMiddleOfTheLoop(t *testing.T) {
	t.Parallel()

	release := filepath.Join(t.TempDir(), "release")
	binary := exec.CommandContext(t.Context(), os.Args[0], loopArg, release) //nolint:gosec // the test binary itself
	pipe, stdout, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, pipe.Close()) })

	binary.Stdout = stdout
	require.NoError(t, binary.Start())
	require.NoError(t, stdout.Close())
	// A loop that did not end by itself ends by its file.
	t.Cleanup(func() { assert.NoError(t, os.WriteFile(release, nil, 0o600)) })

	out := bufio.NewReader(pipe)
	line, err := out.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "loops\n", line)

	require.NoError(t, binary.Process.Kill())
	require.Error(t, binary.Wait(), "the test binary was killed")
	requireEnds(t, out, "the loop still runs after its test binary was killed")
}

func TestLoopUntil_WaitsForItsConditionWhileTheTestProcessLives(t *testing.T) {
	t.Parallel()

	release := filepath.Join(t.TempDir(), "release")
	ended := make(chan error, 1)

	go func() { ended <- runLoop(release, io.Discard) }()

	select {
	case err := <-ended:
		require.Fail(t, "the loop ended before its condition", "%v", err)
	case <-time.After(300 * time.Millisecond):
	}

	require.NoError(t, os.WriteFile(release, nil, 0o600))

	select {
	case err := <-ended:
		require.NoError(t, err)
	case <-time.After(goneWait):
		require.Fail(t, "the loop still runs after its condition came")
	}
}

func TestAwaitGone_ReturnsOnlyWhenTheProcessIsGone(t *testing.T) {
	t.Parallel()

	process := exec.CommandContext(t.Context(), "sleep", "600")
	require.NoError(t, process.Start())

	gone := make(chan struct{})

	go func() {
		exectest.AwaitGone(process.Process.Pid)
		close(gone)
	}()

	select {
	case <-gone:
		require.Fail(t, "the wait ended while the process lives")
	case <-time.After(300 * time.Millisecond):
	}

	require.NoError(t, process.Process.Kill())
	require.Error(t, process.Wait(), "the process was killed")

	select {
	case <-gone:
	case <-time.After(goneWait):
		require.Fail(t, "the wait goes on after the process is gone")
	}
}
