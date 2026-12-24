package bubblewrap_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

// fakeBwrap is a bwrap that writes each of its arguments on a line of the file args beside it, drops its own options and runs the command after them.
const fakeBwrap = `#!/bin/sh
printf '%s\n' "$@" > "$(dirname "$0")/args"
while [ $# -gt 0 ]; do
	case $1 in
	--ro-bind|--bind-try|--ro-bind-try|--symlink) shift 3 ;;
	--dev|--proc|--tmpfs) shift 2 ;;
	--unshare-net) shift ;;
	*) break ;;
	esac
done
exec "$@"
`

// installed returns a folder that holds a bwrap with the text script.
func installed(t *testing.T, script string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, bubblewrap.Program), script))

	return dir
}

// argsOf returns the text of the file args that the fake bwrap in dir wrote: one argument of its call on each line.
func argsOf(t *testing.T, dir string) string {
	t.Helper()

	raw, err := fs.ReadFile(os.DirFS(dir), "args")
	require.NoError(t, err)

	return string(raw)
}

// shell is the environment of a command that runs the system programs.
func shell() []string { return []string{"PATH=/usr/bin:/bin"} }

// emptyOptions are the options of a plan with no path.
func emptyOptions() []string {
	return []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--tmpfs", "/run"}
}

// bare returns the enforcer that finds bubblewrap in dir, on a host with no socket and with a resolver file that is no link, so the options of a test do not
// depend on the host.
func bare(t *testing.T, dir string) bubblewrap.Enforcer {
	t.Helper()

	sockets, resolver := hostView(t, "", "/etc/hosts")

	return bubblewrap.New(dir).WithHostFiles(sockets, resolver)
}

// optionsOf returns the options that Run gives bubblewrap for a plan: each argument of its call before the command.
func optionsOf(t *testing.T, plan sandbox.Plan) []string {
	t.Helper()

	dir := installed(t, fakeBwrap)

	code, err := bare(t, dir).Run(t.Context(), plan, 0, sandbox.Command{Argv: []string{"true"}, Env: shell()})
	require.NoError(t, err)
	require.Zero(t, code)

	options, found := strings.CutSuffix(argsOf(t, dir), "\ntrue\n")
	require.True(t, found, "the command follows the options")

	return strings.Split(options, "\n")
}

func TestRun_AReadPathInAWritePathIsWritableAndAWritePathInAReadPathStaysWritable(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{
		Read:  []string{"/tmp/w/deep/r", "/tmp/w", "/tmp/wide", "/tmp/o", "/tmp/o/w/r"},
		Write: []string{"/tmp/w", "/tmp/o/w"},
	}

	assert.Equal(t, append(emptyOptions(),
		"--ro-bind-try", "/tmp/o", "/tmp/o",
		"--bind-try", "/tmp/o/w", "/tmp/o/w",
		"--bind-try", "/tmp/w", "/tmp/w",
		"--ro-bind-try", "/tmp/wide", "/tmp/wide",
	), optionsOf(t, plan), "a read bind after the write bind around it would close that part of the write path")
}

func TestRun_TheRootIsReadOnlyAndTheWritePathsAndTheReadPathsInTmpOutsideThemAreBoundInPathOrder(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{
		Read:  []string{"/usr", "/home/o/state/trees/p/1", "/tmp/review/work", "/tmp/b1/run/login/", "/tmpfiles/x"},
		Write: []string{"/dev/null", "/dev/tty", "/proc/self", "/home/o/state/trees/p/1", "/tmp/b1/run", "/tmp/b1/run/../run", "/home/o/.claude"},
	}

	assert.Equal(t, []string{
		"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--tmpfs", "/run",
		"--bind-try", "/home/o/.claude", "/home/o/.claude",
		"--bind-try", "/home/o/state/trees/p/1", "/home/o/state/trees/p/1",
		"--bind-try", "/tmp/b1/run", "/tmp/b1/run",
		"--ro-bind-try", "/tmp/review/work", "/tmp/review/work",
	}, optionsOf(t, plan), "the device and process files are new mounts, a read path outside /tmp is under the read-only root, "+
		"a read path in a write path gets no bind of its own, and a path that is read and written is bound writable once")
}

func TestRun_AnEmptyPlanGetsOnlyTheReadOnlyRootAndTheNewMounts(t *testing.T) {
	t.Parallel()

	assert.Equal(t, emptyOptions(), optionsOf(t, sandbox.Plan{}))
}

func TestRun_APathThatIsNotAbsoluteGetsNoBind(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{Read: []string{"", "tmp/x"}, Write: []string{"", ".", "work", "/tmp/w"}}

	assert.Equal(t, []string{
		"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--tmpfs", "/run",
		"--bind-try", "/tmp/w", "/tmp/w",
	}, optionsOf(t, plan), "bubblewrap would bind its own folder for an empty or relative path")
}

func TestName_IsBubblewrap(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "bubblewrap", bubblewrap.New("").Name())
}

func TestCheck_PassesWhenBubblewrapRunsACommandThatDoesNothing(t *testing.T) {
	t.Parallel()

	dir := installed(t, fakeBwrap)

	require.NoError(t, bare(t, dir).Check())

	assert.Equal(t, strings.Join(append(emptyOptions(), "true"), "\n")+"\n", argsOf(t, dir), "the probe runs the options of the real launch")
}

func TestCheck_ABubblewrapThatCannotMakeANamespaceRefusesWithItsOwnWords(t *testing.T) {
	t.Parallel()

	dir := installed(t, "#!/bin/sh\necho 'bwrap: No permissions to create a new namespace' >&2\nexit 1\n")

	err := bubblewrap.New(dir).Check()

	require.ErrorIs(t, err, sandbox.ErrUnavailable)
	require.ErrorContains(t, err, "bwrap cannot start a sandbox (")
	require.ErrorContains(t, err, "No permissions to create a new namespace", "the reason of bubblewrap reaches the step")
}

func TestCheck_AMissingBubblewrapRefuses(t *testing.T) {
	t.Parallel()

	err := bubblewrap.New(t.TempDir()).Check()

	require.ErrorIs(t, err, sandbox.ErrUnavailable)
	assert.ErrorContains(t, err, "bwrap is not installed")
}

func TestStart_RunsTheCommandAfterTheOptionsOfThePlanWithItsEnvironmentFolderAndStreams(t *testing.T) {
	t.Parallel()

	dir := installed(t, fakeBwrap)
	// The shell prints the real path of its folder, and the temporary folder of macOS is below a link.
	work, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	plan := sandbox.Plan{Write: []string{work}}

	var out bytes.Buffer

	child, err := bare(t, dir).Start(t.Context(), plan, 0, sandbox.Command{
		Argv: []string{"/bin/sh", "-c", `read line; echo "$line $MARK $(pwd)"`}, Dir: work, Env: append(shell(), "MARK=kept"),
		Stdin: strings.NewReader("hello\n"), Stdout: &out,
	})
	require.NoError(t, err)
	require.NoError(t, child.Wait())

	assert.Equal(t, "hello kept "+work+"\n", out.String(), "the command gets the input, the environment and the folder of the command")

	assert.Equal(t, strings.Join(append(emptyOptions(), "--bind-try", work, work, "/bin/sh", "-c", `read line; echo "$line $MARK $(pwd)"`), "\n")+"\n", argsOf(t, dir))
}

func TestStart_AProgramThatCannotBeStartedIsAnError(t *testing.T) {
	t.Parallel()

	dir := installed(t, "not a program\n")

	_, err := bubblewrap.New(dir).Start(t.Context(), sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"true"}, Env: shell()})

	assert.ErrorContains(t, err, "start bwrap")
}

func TestRun_TheExitCodeOfTheCommandPassesThrough(t *testing.T) {
	t.Parallel()

	code, err := bubblewrap.New(installed(t, fakeBwrap)).Run(t.Context(), sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"/bin/sh", "-c", "exit 7"}, Env: shell()})

	require.NoError(t, err)
	assert.Equal(t, 7, code)
}

func TestRun_TheStartOfTheCommandIsNoted(t *testing.T) {
	t.Parallel()

	var pids []int

	ctx := proc.WithStarted(t.Context(), func(pid int, _ string) { pids = append(pids, pid) })

	_, err := bubblewrap.New(installed(t, fakeBwrap)).Run(ctx, sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"true"}, Env: shell()})

	require.NoError(t, err)
	assert.Len(t, pids, 1)
}

func TestRun_ACommandThatEndsWellGivesZero(t *testing.T) {
	t.Parallel()

	code, err := bubblewrap.New(installed(t, fakeBwrap)).Run(t.Context(), sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"true"}, Env: shell()})

	require.NoError(t, err)
	assert.Zero(t, code)
}

func TestRun_ASignalGivesOneHundredTwentyEightPlusItsNumber(t *testing.T) {
	t.Parallel()

	code, err := bubblewrap.New(installed(t, fakeBwrap)).Run(t.Context(), sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"/bin/sh", "-c", "kill -TERM $$"}, Env: shell()})

	require.NoError(t, err)
	assert.Equal(t, 143, code)
}

func TestRun_AMissingBubblewrapIsAnError(t *testing.T) {
	t.Parallel()

	_, err := bubblewrap.New(t.TempDir()).Run(t.Context(), sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"true"}})

	assert.ErrorContains(t, err, "bwrap is not installed")
}

// refusingWriter fails every write.
type refusingWriter struct{ err error }

func (w refusingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestRun_AWriterThatFailsIsAnErrorOfTheWait(t *testing.T) {
	t.Parallel()

	refused := errors.New("the disk is full")

	_, err := bubblewrap.New(installed(t, fakeBwrap)).Run(context.Background(), sandbox.Plan{}, 0,
		sandbox.Command{Argv: []string{"echo", "output"}, Env: shell(), Stdout: refusingWriter{refused}})

	require.ErrorIs(t, err, refused)
	assert.ErrorContains(t, err, "wait for bwrap")
}

func TestBubblewrap_APlanWithADenyPatternIsRefused(t *testing.T) {
	t.Parallel()

	dir := installed(t, fakeBwrap)
	plan := sandbox.Plan{Write: []string{t.TempDir()}, DenyRead: []string{"/w/.env*"}}
	command := sandbox.Command{Argv: []string{"true"}, Env: shell()}

	child, err := bubblewrap.New(dir).Start(t.Context(), plan, 0, command)
	require.ErrorContains(t, err, "bwrap cannot close a file that matches a deny pattern, so the step did not start")
	assert.Nil(t, child)

	code, err := bubblewrap.New(dir).Run(t.Context(), plan, 0, command)
	require.ErrorContains(t, err, "bwrap cannot close a file")
	assert.Zero(t, code)

	assert.NoFileExists(t, filepath.Join(dir, "args"), "bubblewrap never ran")

	plan.DenyRead = nil
	child, err = bubblewrap.New(dir).Start(t.Context(), plan, 0, command)
	require.NoError(t, err, "the same plan with no pattern starts")
	require.NoError(t, child.Wait())
}

// TestRun_AShellWriteOutsideThePlanFailsAtTheWrite runs a real sh under the real bubblewrap. On Linux it never skips: a host with no working bubblewrap fails the test.
func TestRun_AShellWriteOutsideThePlanFailsAtTheWrite(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap runs on Linux only")
	}

	enforcer := bubblewrap.New("/usr/bin")
	require.NoError(t, enforcer.Check())

	outside, err := os.MkdirTemp("/var/tmp", "outside-the-plan-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(outside) })

	inside := t.TempDir()
	plan := sandbox.Plan{Write: []string{inside}}

	var out bytes.Buffer

	script := "echo ok > " + filepath.Join(inside, "in") + " && echo no > " + filepath.Join(outside, "out")

	code, err := enforcer.Run(t.Context(), plan, 0, sandbox.Command{Argv: []string{"/bin/sh", "-c", script}, Env: shell(), Stdout: &out, Stderr: &out})

	require.NoError(t, err)
	assert.NotZero(t, code)
	assert.Contains(t, out.String(), "Read-only file system")
	assert.FileExists(t, filepath.Join(inside, "in"))
	assert.NoFileExists(t, filepath.Join(outside, "out"))
}
