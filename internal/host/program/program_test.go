package program

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

func TestRun_ALocalProgramRunsInTheWorktreeAndKeepsItsExitCode(t *testing.T) {
	t.Parallel()

	var (
		args []string
		spec proc.ExecRunner
	)

	runs := Programs{
		Trees: treeAt("/tree"),
		Exec: func(s proc.ExecRunner) proc.Runner {
			spec = s

			return scripted{result: model.CommandResult{Stdout: "out", Stderr: "err", ExitCode: 3}, args: &args}
		},
	}

	request := Request{Project: "p", Item: "1", Run: []string{"make", "check"}, Timeout: time.Minute, Stdin: "the text", Env: []string{"PATH=/bin"}}

	got, err := runs.Run(t.Context(), request)
	require.NoError(t, err)
	assert.Equal(t, Output{Stdout: "out", Stderr: "err", RC: 3}, got)
	assert.Equal(t, proc.ExecRunner{Binary: "make", Dir: "/tree", Timeout: time.Minute, Only: []string{"PATH=/bin"}, Stdin: "the text", Job: true}, spec, "the environment of the request replaces the environment of the process")
	assert.Equal(t, []string{"check"}, args)
}

func TestRun_ARequestWithACommitRunsInItsCheckoutAndDiscardsIt(t *testing.T) {
	t.Parallel()

	var spec proc.ExecRunner

	discarded := 0
	runs := Programs{
		Trees: treeAt("/tree"), Exec: execAs(&spec, model.CommandResult{Stdout: "out"}),
		Checkout: func(_ context.Context, project, item, dir, at string) (string, func(), error) {
			assert.Equal(t, []string{"p", "1", "/tree", "c0ffee"}, []string{project, item, dir, at})

			return "/checkout", func() { discarded++ }, nil
		},
	}

	got, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"make"}, At: "c0ffee"})

	require.NoError(t, err)
	assert.Equal(t, "out", got.Stdout)
	assert.Equal(t, "/checkout", spec.Dir)
	assert.Equal(t, 1, discarded)
}

func TestRun_AGateAtACommitGetsTheEnvironmentOfAHostJobAndACommandKeepsItsOwn(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		gate bool
		job  []string
		want []string
	}{
		"a gate":                                {gate: true, job: []string{"LANG=C"}, want: []string{"LANG=C"}},
		"a gate in a build with no environment": {gate: true, want: []string{}},
		"a command":                             {job: []string{"LANG=C"}, want: []string{"OWN=1"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var spec proc.ExecRunner

			runs := Programs{
				Trees: treeAt("/tree"), Exec: execAs(&spec, model.CommandResult{}), JobEnv: test.job,
				Checkout: func(context.Context, string, string, string, string) (string, func(), error) {
					return "/checkout", func() {}, nil
				},
				Local: func(string, string, string, time.Duration) proc.Runner { return gitAnswers{head: "c0ffee"} },
			}

			request := Request{Project: "p", Item: "1", Run: []string{"make"}, Gate: test.gate, At: "c0ffee"}
			if !test.gate {
				request.Env = []string{"OWN=1"}
			}

			_, err := runs.Run(t.Context(), request)

			require.NoError(t, err)
			assert.Equal(t, test.want, spec.Only, "a nil environment is the one of the engine")
		})
	}
}

func TestRun_ARequestWithACommitAndNoCheckoutStartsNoProgram(t *testing.T) {
	t.Parallel()

	fails := func(context.Context, string, string, string, string) (string, func(), error) { return "", nil, errFake }

	for name, test := range map[string]struct {
		runs Programs
		want error
	}{
		"a build with no checkout":   {Programs{Trees: treeAt("/tree")}, errNoCheckout},
		"an item with no worktree":   {Programs{Trees: treeAt(""), Checkout: fails}, errNoCheckout},
		"a checkout that cannot run": {Programs{Trees: treeAt("/tree"), Checkout: fails}, errFake},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			test.runs.Exec = func(proc.ExecRunner) proc.Runner {
				t.Error("the program started")

				return scripted{}
			}

			_, err := test.runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"make"}, At: "c0ffee"})

			require.ErrorIs(t, err, test.want)
		})
	}
}

func TestRun_AGateAtACommitRefusesACheckoutThatItsProgramChanged(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		head, status string
		code         int
		want         string
	}{
		"the same commit and no change": {head: "c0ffee"},
		"another commit":                {head: "beef", want: "the program changed the commit or the files of its checkout"},
		"a changed file":                {head: "c0ffee", status: " M a.txt", want: "the program changed the commit or the files of its checkout"},
		"a git that fails":              {head: "c0ffee", code: 1, want: "/checkout"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var spec proc.ExecRunner

			runs := Programs{
				Trees: treeAt("/tree"), Exec: execAs(&spec, model.CommandResult{}),
				Checkout: func(context.Context, string, string, string, string) (string, func(), error) {
					return "/checkout", func() {}, nil
				},
				Local: func(string, string, string, time.Duration) proc.Runner {
					return gitAnswers{head: test.head, status: test.status, code: test.code}
				},
			}

			_, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"make"}, Gate: true, At: "c0ffee"})

			if test.want == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, test.want)
		})
	}
}

// gitAnswers is a git that gives the status text to git status, and the head and a tree to any other call.
type gitAnswers struct {
	head, status string
	code         int
}

func (g gitAnswers) Run(_ context.Context, args []string) model.CommandResult {
	if slices.Contains(args, "status") {
		return model.CommandResult{Stdout: g.status, ExitCode: g.code}
	}

	return model.CommandResult{Stdout: g.head + "\ntree\n", ExitCode: g.code}
}

func TestRun_ARequestWhoseContextIsDoneStartsNoProgram(t *testing.T) {
	t.Parallel()

	for name, done := range map[string]bool{"a_live_context_runs_it": false, "a_done_context_starts_nothing": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := t.TempDir()
			marker := filepath.Join(tree, "ran")
			runs := Programs{Trees: treeAt(tree), Exec: realExec}

			ctx, cancel := context.WithCancel(t.Context())
			if done {
				cancel()
			}
			defer cancel()

			_, err := runs.Run(ctx, Request{Project: "p", Item: "1", Run: []string{"touch", marker}, Timeout: time.Minute})
			require.NoError(t, err)

			_, statErr := os.Stat(marker)
			assert.Equal(t, done, os.IsNotExist(statErr), "the real runner starts the program only under a live context")
		})
	}
}

func TestRun_ACappedProgramGetsTheCapAndOnlyAForkFailureNamesIt(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		result model.CommandResult
		cap    int
		note   bool
	}{
		"fork failure in stderr":         {model.CommandResult{Stdout: "out", Stderr: "sh: fork: Resource temporarily unavailable", ExitCode: 2}, 5, true},
		"cannot fork in stdout":          {model.CommandResult{Stdout: "out: Cannot fork", ExitCode: 2}, 5, true},
		"bash retry in stderr":           {model.CommandResult{Stdout: "out", Stderr: "bash: fork: retry: no child", ExitCode: 2}, 5, true},
		"a failure with another cause":   {model.CommandResult{Stdout: "out", Stderr: "assertion failed", ExitCode: 1}, 5, false},
		"a fork text but exit code 0":    {model.CommandResult{Stdout: "out", Stderr: "Cannot fork", ExitCode: 0}, 5, false},
		"a fork failure with no cap set": {model.CommandResult{Stdout: "out", Stderr: "Cannot fork", ExitCode: 2}, 0, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var spec proc.ExecRunner

			runs := Programs{Trees: treeAt("/tree"), Exec: execAs(&spec, tc.result)}

			got, err := runs.Run(t.Context(), Request{Run: []string{"probe"}, MaxNewProcesses: tc.cap})
			require.NoError(t, err)
			assert.Equal(t, tc.cap, spec.MaxNewProcesses)
			assert.Equal(t, tc.result.ExitCode, got.RC)
			assert.True(t, strings.HasPrefix(got.Stdout, "out"), "the output of the program stays first")
			assert.Equal(t, tc.note, strings.Contains(got.Stdout, "max_new_processes = 5"))
		})
	}
}

func TestRun_ACapThatCannotBeCountedOrSetFailsTheStepWithItsCause(t *testing.T) {
	t.Parallel()

	var spec proc.ExecRunner

	runs := Programs{Trees: treeAt("/tree"), Exec: execAs(&spec, model.CommandResult{ExitCode: proc.ExitCapFailed, SetupErr: errors.New("could not set max_new_processes = 9: no")})}

	got, err := runs.Run(t.Context(), Request{Run: []string{"probe"}, MaxNewProcesses: 9})

	require.EqualError(t, err, "could not set max_new_processes = 9: no")
	assert.Empty(t, got.Stdout)

	exit125 := Programs{Trees: treeAt("/tree"), Exec: execAs(&spec, model.CommandResult{ExitCode: proc.ExitCapFailed, Stderr: "could not open the thing"})}

	got, err = exit125.Run(t.Context(), Request{Run: []string{"probe"}, MaxNewProcesses: 9})
	require.NoError(t, err, "a command that exits with 125 by itself is not a cap failure")
	assert.Equal(t, proc.ExitCapFailed, got.RC)
}

func TestRun_ACappedProgramThatExits125WithCouldNotKeepsItsResult(t *testing.T) { //nolint:paralleltest // the cap counts every process of the user
	runs := New(emptyConfig(), Wiring{Trees: treeAt(t.TempDir())})

	got, err := runs.Run(t.Context(), Request{Run: []string{"sh", "-c", `echo out; echo "could not open the thing" >&2; exit 125`}, MaxNewProcesses: 1000})

	require.NoError(t, err)
	assert.Equal(t, 125, got.RC)
	assert.Contains(t, got.Stdout, "out\n")
}

func TestRun_ACommandStepGetsOnlyTheEnvironmentOfItsRequestAndItsStdin(t *testing.T) {
	t.Setenv("BEEHEST_TEST_SECRET", "secret")

	runs := New(emptyConfig(), Wiring{Trees: treeAt(t.TempDir())})

	got, err := runs.Run(t.Context(), Request{Run: []string{"sh", "-c", "env; cat"}, Stdin: "from stdin\n", Env: []string{"A=1"}})

	require.NoError(t, err)
	assert.Equal(t, 0, got.RC)
	assert.Contains(t, got.Stdout, "A=1\n")
	assert.Contains(t, got.Stdout, "from stdin\n")
	assert.NotContains(t, got.Stdout, "BEEHEST_TEST_SECRET")
}

func TestRun_RefuseAnEmptyProgramAndAFailedTreeLookup(t *testing.T) {
	t.Parallel()

	_, err := Programs{}.Run(t.Context(), Request{})
	require.ErrorIs(t, err, ErrEmptyCommand)

	_, err = Programs{Trees: treeFails{}}.Run(t.Context(), Request{Item: "7", Run: []string{"x"}})
	require.ErrorIs(t, err, errFake)
	require.ErrorContains(t, err, "find the folder of item 7")
}

func TestRun_AnItemWithNoWorktreeRunsTheProgramInAnEmptyFolderThatIsRemoved(t *testing.T) {
	t.Parallel()

	process, err := os.Getwd()
	require.NoError(t, err)

	runs := New(emptyConfig(), Wiring{Trees: treeAt("")})

	got, err := runs.Run(t.Context(), Request{Run: []string{"sh", "-c", "pwd -P; ls -A | wc -l; touch marker"}})

	require.NoError(t, err)
	assert.Equal(t, 0, got.RC)

	lines := strings.Fields(got.Stdout)
	require.Len(t, lines, 2)

	ran, err := filepath.EvalSymlinks(process)
	require.NoError(t, err)
	assert.NotEqual(t, ran, lines[0], "the program must not run in the folder of the process")
	assert.Equal(t, "0", lines[1], "the folder starts empty")
	assert.NoDirExists(t, lines[0], "the folder is removed after the program ends")
	assert.NoFileExists(t, filepath.Join(process, "marker"))
}

func TestRun_AProgramThatCannotGetItsEmptyFolderIsRefused(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))

	runs := New(emptyConfig(), Wiring{Trees: treeAt("")})

	_, err := runs.Run(t.Context(), Request{Item: "7", Run: []string{"true"}})

	require.ErrorContains(t, err, "make an empty folder for the command of item 7")
}

func TestRun_ARequestForAnEmptyFolderRunsThereWhateverWorktreeTheItemHas(t *testing.T) {
	t.Parallel()

	tree := t.TempDir()
	runs := Programs{Trees: treeAt(tree), Exec: realExec}

	got, err := runs.Run(t.Context(), Request{Item: "1", Run: []string{"pwd", "-P"}, EmptyFolder: true})

	require.NoError(t, err)

	resolved, err := filepath.EvalSymlinks(tree)
	require.NoError(t, err)
	assert.NotEqual(t, resolved, strings.TrimSpace(got.Stdout), "the folder of the item is not the folder of the program")
	assert.NoDirExists(t, strings.TrimSpace(got.Stdout))

	_, err = Programs{Trees: treeFails{}, Exec: realExec}.Run(t.Context(), Request{Item: "1", Run: []string{"true"}, EmptyFolder: true})
	require.NoError(t, err, "a request for an empty folder asks the trees for nothing")
}

func TestRun_ARequestWithKeepEndHoldsOnlyTheEndOfTheOutput(t *testing.T) {
	t.Parallel()

	got, err := Programs{Exec: realExec}.Run(t.Context(), Request{Item: "1", Run: []string{"printf", `first\nlast\n`}, EmptyFolder: true, KeepEnd: 6})

	require.NoError(t, err)
	assert.NotContains(t, got.Stdout, "first")
	assert.Contains(t, got.Stdout, "last\n")
}

func TestRun_ARequestWithATreeStartRunsInTheWorktreeMadeAgainAtThatCommitAndAnyOtherInAnEmptyFolder(t *testing.T) {
	t.Parallel()

	tree, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	var starts []string

	runs := Programs{Trees: goneTree{dir: tree, starts: &starts}, Exec: realExec}

	for _, request := range []Request{{Item: "1", TreeStart: "abc123"}, {Item: "1"}, {Item: "7"}} {
		request.Run = []string{"pwd", "-P"}
		got, err := runs.Run(t.Context(), request)

		require.NoError(t, err, request.Item)
		assert.Equal(t, request.TreeStart != "", strings.TrimSpace(got.Stdout) == tree, "item %s with start %q ran in %s", request.Item, request.TreeStart, got.Stdout)
	}

	assert.Equal(t, []string{"abc123"}, starts, "only the request with a tree start made the worktree again, at that commit")

	_, err = Programs{Trees: treeFails{}}.Run(t.Context(), Request{Item: "1", TreeStart: "abc123", Run: []string{"x"}})
	require.ErrorIs(t, err, errFake, "a worktree that cannot be made again refuses the command")
}

func TestRun_AProgramDoesNotStartWhenTheDiskIsUnderTheFloor(t *testing.T) {
	t.Parallel()

	started := 0
	runs := Programs{
		Trees: treeAt("/tree"),
		Disk:  func(context.Context, string) error { return errFake },
		Exec: func(spec proc.ExecRunner) proc.Runner {
			started++

			return spec
		},
	}

	_, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"true"}})

	require.ErrorIs(t, err, errFake)
	assert.Zero(t, started, "no program started")
}

func TestCheckDisk_ChecksNothingWithNoDiskAndAsksTheDiskOtherwise(t *testing.T) {
	t.Parallel()

	require.NoError(t, Programs{}.CheckDisk(t.Context(), "p"))

	var asked string

	runs := Programs{Disk: func(_ context.Context, project string) error {
		asked = project

		return errFake
	}}

	require.ErrorIs(t, runs.CheckDisk(t.Context(), "p"), errFake)
	assert.Equal(t, "p", asked)
}

// fakeSandbox is the sandbox of the programs that records which run a request chose.
type fakeSandbox struct {
	applies bool
	asked   *model.Sandbox
	ran     string
	dir     string
	code    int
}

func (f *fakeSandbox) sandbox() Sandbox {
	return Sandbox{
		Applies: func(_ string, program bool) bool { return f.applies && program },
		Asked: func(_ string, box *model.Sandbox) Box {
			f.asked = box

			return Box{Run: f.runAs("run"), RunOwn: f.runAs("own")}
		},
	}
}

// runAs returns the run of the box that records the kind it is.
func (f *fakeSandbox) runAs(kind string) SandboxRun {
	return func(_ context.Context, _, dir string, argv, _ []string, _ time.Duration) (string, int) {
		return f.record(kind, dir, argv)
	}
}

func (f *fakeSandbox) record(kind, dir string, argv []string) (string, int) {
	f.ran, f.dir = kind, dir

	return "plan " + strings.Join(argv, " "), f.code
}

func TestRun_ACommandWithTheSandboxKeywordRunsUnderTheSandboxWhateverTheProjectSays(t *testing.T) {
	t.Parallel()

	fake := &fakeSandbox{code: 6}
	box := &model.Sandbox{Network: []string{"example.org"}}
	runs := Programs{Trees: treeAt("/tree"), Sandbox: fake.sandbox()}

	got, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"go", "env"}, Sandbox: box})

	require.NoError(t, err)
	assert.Equal(t, Output{Stdout: "plan go env", RC: 6}, got, "the output is what the sandbox printed, with the exit code")
	assert.Equal(t, "run", fake.ran, "an item with a folder runs in it")
	assert.Equal(t, "/tree", fake.dir)
	assert.Same(t, box, fake.asked, "the keyword of the call reaches the sandbox")
}

func TestRun_ACommandWithTheSandboxKeywordAndNoItemFolderRunsInAnEmptyFolderOfItsOwn(t *testing.T) {
	t.Parallel()

	fake := &fakeSandbox{}
	runs := Programs{Trees: treeAt(""), Sandbox: fake.sandbox()}

	_, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"true"}, Sandbox: &model.Sandbox{}})

	require.NoError(t, err)
	assert.Equal(t, "own", fake.ran, "a folder that beehest made is the own folder of the sandbox")
	assert.NotEmpty(t, fake.dir)
	assert.NoDirExists(t, fake.dir, "the folder is removed after the run")
}

func TestRun_AProgramThatCannotGetItsEmptyFolderUnderTheSandboxIsRefused(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))

	fake := &fakeSandbox{}
	runs := Programs{Trees: treeAt(""), Sandbox: fake.sandbox()}

	_, err := runs.Run(t.Context(), Request{Item: "7", Run: []string{"true"}, Sandbox: &model.Sandbox{}})

	require.ErrorContains(t, err, "make an empty folder for the command of item 7")
	assert.Empty(t, fake.ran, "the sandbox ran nothing")
}

func TestRun_AGateRunsUnderTheSandboxOnlyWhenTheSandboxAppliesToIt(t *testing.T) {
	t.Parallel()

	for name, applies := range map[string]bool{"the sandbox applies": true, "the sandbox does not apply": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeSandbox{applies: applies}

			var spec proc.ExecRunner

			runs := Programs{Trees: treeAt("/tree"), Sandbox: fake.sandbox(), Exec: execAs(&spec, model.CommandResult{})}

			_, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"make"}, Gate: true})

			require.NoError(t, err)
			assert.Equal(t, applies, fake.ran == "run")
			assert.Equal(t, !applies, spec.Binary == "make", "a gate that the sandbox does not take runs as a plain program")

			_, err = runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"make"}})
			require.NoError(t, err)
			assert.Equal(t, "make", spec.Binary, "a call that is no gate and has no keyword runs outside the sandbox")
		})
	}
}

func TestGit_ReturnsTheTrimmedOutputAndNamesTheFailureWithTheDirAndStderr(t *testing.T) {
	t.Parallel()

	var (
		asked []string
		name  string
	)

	local := func(project, binary, dir string, timeout time.Duration) proc.Runner {
		name = project + " " + binary + " " + dir + " " + timeout.String()

		return scripted{result: model.CommandResult{Stdout: " abc\n"}, args: &asked}
	}

	got, err := Programs{Local: local}.Git(t.Context(), "p", "/tree", time.Minute, "git rev-parse", "rev-parse", "HEAD")

	require.NoError(t, err)
	assert.Equal(t, "abc", got)
	assert.Equal(t, []string{"rev-parse", "HEAD"}, asked)
	assert.Equal(t, "p git /tree 1m0s", name)

	failing := func(string, string, string, time.Duration) proc.Runner {
		return scripted{result: model.CommandResult{ExitCode: 128, Stderr: "not a repository\n"}}
	}

	_, err = Programs{Local: failing}.Git(t.Context(), "p", "/tree", time.Minute, "git rev-parse", "rev-parse")

	require.EqualError(t, err, "git rev-parse in /tree: not a repository")
}

func TestResolve_PassesTheChoiceThroughWithNoDeclaredFunctionAndAsksItOtherwise(t *testing.T) {
	t.Parallel()

	got, err := Programs{}.Resolve("p", "gpu")
	require.NoError(t, err)
	assert.Equal(t, "gpu", got)

	runs := Programs{Declared: func(project, cluster string) (string, error) { return project + "/" + cluster, errFake }}

	got, err = runs.Resolve("p", "gpu")
	require.ErrorIs(t, err, errFake)
	assert.Equal(t, "p/gpu", got)
}

func TestRun_AGateWithAZeroSandboxRunsAsAPlainProgram(t *testing.T) {
	t.Parallel()

	var spec proc.ExecRunner

	runs := Programs{Trees: treeAt("/tree"), Exec: execAs(&spec, model.CommandResult{})}

	_, err := runs.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"make"}, Gate: true})

	require.NoError(t, err)
	assert.Equal(t, "make", spec.Binary, "a build that wires no sandbox applies none to a gate")
	assert.False(t, Sandbox{}.applies("p", true))
}

func TestRun_ACommandWithTheSandboxKeywordOverAZeroSandboxStartsNothingAndSaysSo(t *testing.T) {
	t.Parallel()

	started := 0
	runs := Programs{Trees: treeAt("/tree"), Exec: func(spec proc.ExecRunner) proc.Runner {
		started++

		return spec
	}}

	for _, tree := range []Programs{runs, {Trees: treeAt(""), Exec: runs.Exec}} {
		got, err := tree.Run(t.Context(), Request{Project: "p", Item: "1", Run: []string{"true"}, Sandbox: &model.Sandbox{}})

		require.NoError(t, err)
		assert.Equal(t, Output{Stdout: "beehest sandbox: this build has no sandbox for the command\n", RC: model.SandboxFailed}, got)
	}

	assert.Zero(t, started, "no program started")
}

func TestRun_AGateKeepsWhatItsProgramPrintedAndACommandDoesNot(t *testing.T) {
	t.Parallel()

	var spec proc.ExecRunner

	runs := Programs{
		Trees: treeAt("/tree"), Exec: execAs(&spec, model.CommandResult{Stdout: "boom\n", Stderr: "why\n", ExitCode: 1}),
		Here: func(string, string) (time.Duration, bool, error) { return time.Hour, true, nil },
	}

	for name, tc := range map[string]struct {
		request Request
		want    string
	}{
		"a gate":                          {request: Request{Gate: true}, want: "boom\n"},
		"a gate of a job on this machine": {request: Request{Gate: true, Host: "build"}, want: "boom\nwhy\n"},
		"a command":                       {request: Request{}, want: ""},
	} {
		tc.request.Project, tc.request.Item, tc.request.Run = "p", "1", []string{"make"}

		got, err := runs.Run(t.Context(), tc.request)

		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got.Printed, name)
	}
}
