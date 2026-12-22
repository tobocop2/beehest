package gitreads

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/enforcers"
)

// recorded is an enforcer that runs nothing and returns the exit code 3 with runErr.
type recorded struct {
	runErr error
}

func (*recorded) Name() string { return "recorded" }

func (*recorded) Check() error { return nil }

func (r *recorded) Run(context.Context, sandbox.Plan, int, sandbox.Command) (int, error) {
	return 3, r.runErr
}

// passThrough is an enforcer that records the plan and runs the command as it is, with no restriction.
type passThrough struct {
	plan sandbox.Plan
}

func (*passThrough) Name() string { return "pass" }

func (*passThrough) Check() error { return nil }

func (p *passThrough) Run(ctx context.Context, plan sandbox.Plan, _ int, command sandbox.Command) (int, error) {
	p.plan = plan

	run := exec.CommandContext(ctx, command.Argv[0], command.Argv[1:]...) //nolint:gosec // the test runs the git that its own search path finds
	run.Dir, run.Env = command.Dir, command.Env
	run.Stdin, run.Stdout, run.Stderr = command.Stdin, command.Stdout, command.Stderr

	err := run.Run()

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}

	return 0, err
}

// shellWords returns the words that a POSIX shell makes of line.
func shellWords(t *testing.T, line string) []string {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), "sh", "-c", `for word in `+line+`; do printf '%s\n' "$word"; done`).Output() //nolint:gosec // a test reads its own line
	require.NoError(t, err)

	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

// The helper runs git upload-pack on the folder under the enforcer of the call, with read on the folder and on what git reads to start only, write on the
// null device only and no network, and answers the advertisement of the repository on its standard output.
func TestRunUploadPack_AnswersUploadPackOnTheFolderUnderTheEnforcer(t *testing.T) {
	t.Parallel()

	folder := evaluated(t, t.TempDir())
	// The repository holds a commit: an older git, such as 2.39 of Apple, names no setting in the advertisement of an empty repository.
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "one"},
	} {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", folder}, args...)...).CombinedOutput() //nolint:gosec // a test runs git on its own temporary folder
		require.NoError(t, err, string(out))
	}

	enforcer := &passThrough{}
	tools := MachineTools()
	tools.Choose = func(name string) (sandbox.Enforcer, error) {
		assert.Equal(t, "pass", name)

		return enforcer, nil
	}

	var stdout, stderr bytes.Buffer

	args := []string{"beehest", UploadPackArg, "pass", folder, folder}
	code, helper := RunUploadPack(t.Context(), args, config.ProcessEnv(), tools, HelperIO{Stdin: strings.NewReader("0000"), Stdout: &stdout, Stderr: &stderr})
	assert.True(t, helper)
	assert.Zero(t, code, stderr.String())
	assert.Contains(t, stdout.String(), "allow-tip-sha1-in-want", "the advertisement names the any-object setting that the helper passes to git")

	require.NotEmpty(t, enforcer.plan.Read)
	assert.Equal(t, folder, enforcer.plan.Read[len(enforcer.plan.Read)-1], "the folder is read")
	assert.Equal(t, []string{os.DevNull}, enforcer.plan.Write)
	assert.False(t, enforcer.plan.Network)

	for _, system := range sandbox.SystemRead() {
		assert.NotContains(t, enforcer.plan.Read, system, "no system folder is read whole")
	}
}

// A name that the table of enforcers of this machine does not hold is an error that says why none runs.
func TestChooseEnforcer_RefusesANameThatTheTableOfThisMachineDoesNotHold(t *testing.T) {
	t.Parallel()

	_, err := ChooseEnforcer("no-such-enforcer")
	require.ErrorIs(t, err, sandbox.ErrUnavailable)
	require.ErrorContains(t, err, "no-such-enforcer")
}

// The empty name asks every enforcer of the order of this machine: it returns one that runs, or an error that holds the reason of each enforcer that cannot.
func TestChooseEnforcer_TriesEachEnforcerOfTheOrderOfThisMachine(t *testing.T) {
	t.Parallel()

	got, err := ChooseEnforcer("")
	if err == nil {
		require.NotNil(t, got)
		require.NoError(t, got.Check())

		return
	}

	require.ErrorIs(t, err, sandbox.ErrUnavailable)
	require.NotEmpty(t, enforcers.Order())

	table := enforcers.Table()
	for _, key := range enforcers.Order() {
		reason := table[key].Check()
		require.Error(t, reason, key)
		require.ErrorContains(t, err, reason.Error(), key)
	}
}

// unavailable is an enforcer that cannot run here.
type unavailable struct{}

func (unavailable) Name() string { return "unavailable" }

func (unavailable) Check() error { return fmt.Errorf("%w: down", sandbox.ErrUnavailable) }

func (unavailable) Run(context.Context, sandbox.Plan, int, sandbox.Command) (int, error) {
	return 0, nil
}

// The empty name picks the first enforcer of the order that can run, a name picks that enforcer, and an enforcer that cannot run or a name that the table
// does not hold gives no enforcer and says why.
func TestChooseFrom_PicksTheFirstThatRunsOrTheNamedEnforcerAndRefusesWhatCannotRun(t *testing.T) {
	t.Parallel()

	up := &recorded{}
	table := map[string]sandbox.Enforcer{"down": unavailable{}, "up": up}
	order := []string{"down", "up"}

	got, err := chooseFrom(table, order, "")
	require.NoError(t, err)
	assert.Same(t, up, got)

	got, err = chooseFrom(table, order, "up")
	require.NoError(t, err)
	assert.Same(t, up, got)

	got, err = chooseFrom(table, order, "down")
	require.ErrorIs(t, err, sandbox.ErrUnavailable)
	assert.Nil(t, got)

	_, err = chooseFrom(table, order, "nope")
	require.ErrorIs(t, err, sandbox.ErrUnavailable)
	require.ErrorContains(t, err, "nope")
}

// The tools of this machine choose by the table of enforcers and find the git of the search path.
func TestMachineTools_ChooseByTheTableOfEnforcersAndFindTheGitOfTheSearchPath(t *testing.T) {
	t.Parallel()

	tools := MachineTools()

	_, err := tools.Choose("no-such-enforcer")
	require.ErrorIs(t, err, sandbox.ErrUnavailable)

	git, err := tools.Git(t.Context(), config.ProcessEnv()["PATH"])
	require.NoError(t, err)
	require.NotEmpty(t, git.Reads)
	assert.Equal(t, git.Binary, git.Reads[0])
	assert.FileExists(t, git.Binary)
}

func TestUploadPackProgram_KeepsEachWordWholeForTheShell(t *testing.T) {
	t.Parallel()

	program := UploadPackProgram("/a b/beehest", "seat'belt", "/c $d/e")
	assert.Equal(t, []string{"/a b/beehest", UploadPackArg, "seat'belt", "/c $d/e", "/x"}, shellWords(t, program+" /x"))
}

func TestRunUploadPack_LeavesAnotherCallAlone(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"beehest", "version"}, {"beehest", "--other", "a", "b", "c"}, {"beehest", UploadPackArg, "a", "b"}} {
		code, helper := RunUploadPack(t.Context(), args, nil, CopyTools{}, HelperIO{})
		assert.False(t, helper, "%q", args)
		assert.Zero(t, code)
	}
}

func TestRunUploadPack_AnEnforcerOrAGitThatCannotRunOrStartStopsTheCopyAndSaysWhy(t *testing.T) {
	t.Parallel()

	found := func(context.Context, string) (GitProgram, error) { return GitProgram{Binary: "/g/git"}, nil }
	cases := map[string]CopyTools{
		"no enforcer": {Choose: func(string) (sandbox.Enforcer, error) {
			return nil, fmt.Errorf("%w: none here", sandbox.ErrUnavailable)
		}, Git: found},
		"a start that fails": {Choose: func(string) (sandbox.Enforcer, error) { return &recorded{runErr: errors.New("none here")}, nil }, Git: found},
		"a git whose read set cannot be found": {Choose: func(string) (sandbox.Enforcer, error) { return &recorded{}, nil }, Git: func(context.Context, string) (GitProgram, error) {
			return GitProgram{}, errors.New("none here")
		}},
	}

	for name, tools := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var stderr bytes.Buffer

			code, helper := RunUploadPack(t.Context(), []string{"beehest", UploadPackArg, "x", "/c", "/c"}, nil, tools, HelperIO{Stderr: &stderr})
			assert.True(t, helper)
			assert.Equal(t, uploadPackFailed, code)
			assert.Contains(t, stderr.String(), "none here")
			assert.Contains(t, stderr.String(), "did not start")
		})
	}
}

func (*recorded) Start(context.Context, sandbox.Plan, int, sandbox.Command) (*exec.Cmd, error) {
	return nil, errors.ErrUnsupported
}

func (*passThrough) Start(context.Context, sandbox.Plan, int, sandbox.Command) (*exec.Cmd, error) {
	return nil, errors.ErrUnsupported
}

func (unavailable) Start(context.Context, sandbox.Plan, int, sandbox.Command) (*exec.Cmd, error) {
	return nil, errors.ErrUnsupported
}
