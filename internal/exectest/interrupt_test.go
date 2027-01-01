package exectest_test

import (
	"flag"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// ignoresInterrupt is the argument that makes the test below the process that ignores SIGINT.
const ignoresInterrupt = "ignores-interrupt"

// A reset does not undo an ignore for the programs that start later, so only a child of the test process ignores SIGINT.
func TestTakeInterrupt_AStandInCanTrapSIGINTAlsoWhenTheTestProcessIgnoresIt(t *testing.T) {
	t.Parallel()

	if flag.Arg(0) != ignoresInterrupt {
		args := []string{"-test.run=^" + t.Name() + "$", "-test.v"}
		// The coverage of the child counts with the coverage of this process when both write to one folder.
		if dir := flag.Lookup("test.gocoverdir").Value.String(); dir != "" {
			args = append(args, "-test.gocoverdir="+dir)
		}

		out, err := exec.CommandContext(t.Context(), os.Args[0], append(args, ignoresInterrupt)...).CombinedOutput() //nolint:gosec // this test program with its own test name
		require.NoError(t, err, string(out))
		assert.Contains(t, string(out), "--- PASS: "+t.Name())

		return
	}

	signal.Ignore(os.Interrupt)

	trap := func() string {
		out, err := exec.CommandContext(t.Context(), "sh", "-c", "trap 'echo trapped' INT; kill -INT $$; echo end").Output()
		require.NoError(t, err)

		return string(out)
	}

	require.Equal(t, "end\n", trap(), "a shell that starts with SIGINT ignored cannot trap it")

	exectest.TakeInterrupt()

	assert.Equal(t, "trapped\nend\n", trap())
}

// endsOnInterrupt is the argument that makes the test below the process that takes the interrupt and then sends itself one.
const endsOnInterrupt = "ends-on-interrupt"

// The test is not parallel: it changes what the whole test process does on SIGINT.
func TestTakeInterrupt_ATestProcessThatDoesNotIgnoreSIGINTStillEndsOnIt(t *testing.T) { //nolint:paralleltest // it changes the signals of the process
	if flag.Arg(0) == endsOnInterrupt {
		exectest.TakeInterrupt()
		require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGINT))
		// The signal comes on another thread, so the end of the process takes a moment.
		time.Sleep(5 * time.Second)

		return
	}

	// A signal that this process takes is the default one in its child, also when this process was started with SIGINT ignored.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	t.Cleanup(func() { signal.Stop(signals) })

	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", endsOnInterrupt) //nolint:gosec // this test program with its own test name

	var exit *exec.ExitError

	require.ErrorAs(t, child.Run(), &exit, "the child ran to its end")

	status, ok := exit.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	assert.True(t, status.Signaled() && status.Signal() == syscall.SIGINT, exit.String())
}
