package exectest_test

import (
	"bytes"
	"context"
	"flag"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// The cases run in a test copy: a test run that was started with hangups and interrupts ignored hands both to the held program, which then answers.
func TestGroupStop_AProgramInTheGroupOfTheCommandDiesAndOneOutsideAnswers(t *testing.T) {
	t.Parallel()

	if _, copied := exectest.InTestCopy(); !copied {
		out, err := exectest.TestCopy(t.Context(), t.Name(), t.TempDir()).CombinedOutput()

		require.NoError(t, err, string(out))
		require.Contains(t, string(out), "--- PASS: "+t.Name())

		return
	}

	for name, test := range map[string]struct {
		own  string
		want string
	}{
		"in the group": {own: `exec "$0"`, want: ""},
		"outside":      {own: `set -m; "$0" & wait`, want: "answered\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()

			folder := t.TempDir()
			require.NoError(t, exectest.Held(folder, "held", "echo answered"))

			var out bytes.Buffer

			// The command drops both signals itself, so it lives on; the held program gets the handling of its place.
			cmd := exec.CommandContext(ctx, "bash", "-c", "trap : HUP INT; "+test.own, filepath.Join(folder, "held")) //nolint:gosec // both scripts are in the table above
			cmd.Stdout = &out

			t.Log(exectest.GroupStop(ctx, cmd, folder)) // a command that a signal ends returns an error

			assert.Equal(t, test.want, out.String())
		})
	}
}

// signalReport is a command for GroupStop, a shell script whose $0 is the folder. It says that it started, waits for its release and prints whether
// it got it and which signals it got. The wait ends after half a minute.
const signalReport = `hup=0 int=0 released=0; trap 'hup=1' HUP; trap 'int=1' INT; : > "$0/started"
n=0; while [ ! -e "$0/release" ] && [ $n -lt 600 ]; do sleep 0.05; n=$((n+1)); done
[ -e "$0/release" ] && released=1; echo "released=$released hup=$hup int=$int"; exit 3`

// trapShell returns the shell that runs signalReport. The sh of macOS is bash 3.2, which can lose one of two signals that come together.
func trapShell() string {
	if runtime.GOOS == "darwin" {
		return "/bin/dash"
	}

	return "/bin/sh"
}

// GroupStop runs here in the test process. The command is a test copy that takes both signals and then becomes a shell, which gets their default
// handling and so can trap them, however the test run was started.
func TestGroupStop_SignalsTheCommandReleasesItAndReturnsItsResult(t *testing.T) {
	t.Parallel()

	if folder, copied := exectest.InTestCopy(); copied {
		require.NoError(t, syscall.Exec(trapShell(), []string{"sh", "-c", signalReport, folder}, []string{"PATH=/bin:/usr/bin"})) //nolint:gosec // the script is the constant above
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	folder := t.TempDir()
	cmd := exectest.TestCopy(ctx, t.Name(), folder)

	var out bytes.Buffer

	cmd.Stdout = &out

	err := exectest.GroupStop(ctx, cmd, folder)

	require.EqualError(t, err, "exit status 3", out.String())
	assert.Contains(t, out.String(), "released=1 hup=1 int=1\n")
}

func TestGroupStop_ReturnsTheErrorOfACommandThatCannotStart(t *testing.T) {
	t.Parallel()

	err := exectest.GroupStop(t.Context(), exec.CommandContext(t.Context(), "/nonexistent/program"), t.TempDir())

	require.ErrorContains(t, err, "/nonexistent/program")
}

func TestCancelOnStart_EndsTheContextOnceTheHeldProgramRuns(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	require.NoError(t, exectest.Held(folder, "held", "echo answered"))

	out, err := exec.CommandContext(exectest.CancelOnStart(t.Context(), folder), filepath.Join(folder, "held")).Output() //nolint:gosec // the program that Held just wrote

	require.Error(t, err)
	assert.Empty(t, string(out))
	assert.FileExists(t, filepath.Join(folder, "started"))
}

// The test is not parallel: it changes the arguments and the signals of the whole test process.
func TestInTestCopy_ReadsTheFolderOfACopyOnly(t *testing.T) { //nolint:paralleltest // it changes the arguments and the signals of the process
	_, copied := exectest.InTestCopy()
	require.False(t, copied)

	before := flag.Args()
	cmd := exectest.TestCopy(t.Context(), t.Name(), "/a/folder")

	require.NoError(t, flag.CommandLine.Parse(cmd.Args[len(cmd.Args)-3:]))
	t.Cleanup(func() {
		signal.Reset(syscall.SIGHUP, os.Interrupt)
		require.NoError(t, flag.CommandLine.Parse(append([]string{"--"}, before...)))
	})

	folder, copied := exectest.InTestCopy()

	assert.True(t, copied)
	assert.Equal(t, "/a/folder", folder)
}
