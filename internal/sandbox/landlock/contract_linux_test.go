package landlock_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox/contract"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
)

// TestMain lets the test binary act as the Landlock helper, as beehest does in main, and as the network probe of the loopback test.
func TestMain(m *testing.M) {
	if code, helper := landlock.RunHelper(os.Args, os.Stderr); helper {
		os.Exit(code)
	}

	if len(os.Args) > 1 && os.Args[1] == contract.ProbeArg {
		contract.Probe(os.Args[2:], os.Stdout, moreVerbs)
		os.Exit(0)
	}

	os.Exit(m.Run())
}

func TestEnforcer_PassesTheContractSuite(t *testing.T) {
	t.Parallel()

	abi, err := landlock.ABI()
	t.Logf("Landlock ABI reported by this kernel: %d (error: %v)", abi, err)

	if err := landlock.New().Check(); err != nil {
		t.Skipf("Landlock cannot run on this machine, so the suite has nothing to prove here: %v", err)
	}

	contract.Run(t, landlock.New())
}

// helperExit starts the test binary as the helper with a plan text on its descriptor 3 and returns its exit code and what it printed.
func helperExit(t *testing.T, plan string) (int, string) {
	t.Helper()

	self, err := os.Executable()
	require.NoError(t, err)

	read, write, err := os.Pipe()
	require.NoError(t, err)

	_, err = write.WriteString(plan)
	require.NoError(t, err)
	require.NoError(t, write.Close())

	child := exec.CommandContext(t.Context(), self, "--beehest-landlock-helper") //nolint:gosec // the program is the test binary
	child.ExtraFiles = []*os.File{read}
	out, err := child.CombinedOutput()
	require.NoError(t, read.Close())

	var exited *exec.ExitError
	require.ErrorAs(t, err, &exited)

	return exited.ExitCode(), string(out)
}

func TestRunHelper_APlanThatDoesNotApplyExitsWith125AndNamesTheReason(t *testing.T) {
	t.Parallel()

	code, out := helperExit(t, "not json")
	assert.Equal(t, 125, code)
	assert.Contains(t, out, "read the sandbox plan")

	code, out = helperExit(t, `{"argv":[],"env":[]}`)
	assert.Equal(t, 125, code)
	assert.Contains(t, out, "has no command")
}

func TestRunHelper_AProgramThatIsNotFoundExitsWith127AndRunsNoCode(t *testing.T) {
	t.Parallel()

	code, out := helperExit(t, `{"argv":["beehest-no-such-program"],"env":["PATH=/usr/bin:/bin"]}`)
	assert.Equal(t, 127, code)
	assert.Contains(t, out, "beehest-no-such-program")
}

func TestRunHelper_AProgramThatIsNotStartedAsTheHelperIsLeftAlone(t *testing.T) {
	t.Parallel()

	code, helper := landlock.RunHelper([]string{"beehest", "version"}, os.Stderr)
	assert.False(t, helper)
	assert.Zero(t, code)
}
