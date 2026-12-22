package program

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// jobLimit is the max_run of this machine in the tests of a host job that runs here.
const jobLimit = time.Hour

// here says that every cluster is this machine.
func here(string, string) (time.Duration, bool, error) { return jobLimit, true, nil }

// jobRequest is a command step that names a host.
func jobRequest(timeout time.Duration) Request {
	return Request{Project: "p", Item: "1", Run: []string{"make", "mutation"}, Host: "build", Timeout: timeout}
}

func TestRun_AHostJobOnThisMachineRunsInTheWorktreeWithTheJobEnvironment(t *testing.T) {
	t.Parallel()

	var spec proc.ExecRunner

	runs := Programs{
		Trees: treeAt("/tree"), Here: here, Hosts: noHost, JobEnv: []string{"PATH=/bin"},
		Exec: execAs(&spec, model.CommandResult{Stdout: "finding: a.go:3", Stderr: "make: *** failed", ExitCode: 2}),
	}

	got, err := runs.Run(t.Context(), jobRequest(0))

	require.NoError(t, err)
	assert.Equal(t, Output{Stdout: "finding: a.go:3\nmake: *** failed", RC: 2}, got, "the output is one stream, with the exit code of the program")
	assert.Equal(t, proc.ExecRunner{Binary: "make", Dir: "/tree", Timeout: jobLimit, Only: []string{"PATH=/bin"}, Job: true}, spec)
}

func TestRun_AHostJobOnThisMachineWithNoJobEnvironmentGetsAnEmptyOne(t *testing.T) {
	t.Parallel()

	var spec proc.ExecRunner

	runs := Programs{Trees: treeAt("/tree"), Here: here, Exec: execAs(&spec, model.CommandResult{})}

	_, err := runs.Run(t.Context(), jobRequest(0))

	require.NoError(t, err)
	assert.NotNil(t, spec.Only, "a nil environment is the environment of the engine, with its secrets")
	assert.Empty(t, spec.Only)
}

func TestRun_OnlyAProgramGateThatNamesAHostGetsTheJobEnvironment(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		host string
		want []string
	}{
		"a gate with a host": {"build", []string{"PATH=/bin"}},
		"a gate with none":   {"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var spec proc.ExecRunner

			runs := Programs{Trees: treeAt("/tree"), Here: here, JobEnv: []string{"PATH=/bin"}, Exec: execAs(&spec, model.CommandResult{})}

			request := jobRequest(0)
			request.Gate, request.Host = true, test.host

			_, err := runs.Run(t.Context(), request)

			require.NoError(t, err)
			assert.Equal(t, test.want, spec.Only)
		})
	}
}

func TestRun_TheShorterOfTheCallTimeoutAndMaxRunEndsAHostJobOnThisMachine(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		timeout, want time.Duration
		fails         bool
	}{
		"no timeout of the call": {0, jobLimit, true},
		"a longer timeout":       {2 * jobLimit, jobLimit, true},
		"a shorter timeout":      {time.Minute, time.Minute, false},
		"an equal timeout":       {jobLimit, jobLimit, false},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var spec proc.ExecRunner

			runs := Programs{Trees: treeAt("/tree"), Here: here, Exec: execAs(&spec, model.CommandResult{ExitCode: 124, TimedOut: true})}

			got, err := runs.Run(t.Context(), jobRequest(test.timeout))

			assert.Equal(t, test.want, spec.Timeout)

			if test.fails {
				require.ErrorIs(t, err, ErrHostJob)
				require.ErrorContains(t, err, "host.max_run")

				return
			}

			require.NoError(t, err, "the timeout of the call is a result of the call")
			assert.Equal(t, 124, got.RC)
		})
	}
}

func TestRun_AProgramThatExits124OnThisMachineIsNoStoppedJob(t *testing.T) {
	t.Parallel()

	runs := Programs{Trees: treeAt("/tree"), Here: here, Exec: execAs(new(proc.ExecRunner), model.CommandResult{ExitCode: 124})}

	got, err := runs.Run(t.Context(), jobRequest(0))

	require.NoError(t, err)
	assert.Equal(t, 124, got.RC)
}

func TestRun_AHostJobOnThisMachineRunsUnderTheSandboxOfTheProject(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		out  string
		code int
		is   error
	}{
		"a job that passes":             {"sandbox p plan: {}\nkilled 3\n", 0, nil},
		"a job that fails":              {"sandbox p plan: {}\nlived 1\n", 1, nil},
		"a sandbox with no plan":        {"beehest sandbox: no enforcer\n", model.SandboxFailed, ErrNoSandbox},
		"a sandbox that did not start":  {"sandbox p plan: {}\nbeehest sandbox: no such file", model.SandboxFailed, ErrNoSandbox},
		"a job that max_run ended":      {"sandbox p plan: {}\n", model.ExitTimedOut, ErrHostJob},
		"a job that prints the refusal": {"sandbox p plan: {}\nlog\nbeehest sandbox: text\n", 1, nil},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var env []string

			run := func(_ context.Context, _, _ string, _, given []string, limit time.Duration) (string, int) {
				env = given

				assert.Equal(t, jobLimit, limit)

				return test.out, test.code
			}
			fake := &fakeSandbox{applies: true}
			box := fake.sandbox()
			box.Job = func(string) Box { return Box{Run: run} }

			runs := Programs{Trees: treeAt("/tree"), Here: here, JobEnv: []string{"PATH=/bin"}, Sandbox: box}

			got, err := runs.Run(t.Context(), jobRequest(0))

			assert.Equal(t, []string{"PATH=/bin"}, env)
			assert.Empty(t, fake.ran, "a job is no gate and no call with the sandbox keyword")

			if test.is != nil {
				require.ErrorIs(t, err, test.is)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, Output{Stdout: test.out, RC: test.code}, got)
		})
	}
}

func TestRun_AHostJobGoesToTheClusterWhenItIsNotThisMachine(t *testing.T) {
	t.Parallel()

	hosted := &fakeHost{state: model.JobSucceeded}
	runs := Programs{Hosts: hostOf(hosted), Here: func(string, string) (time.Duration, bool, error) { return 0, false, nil }}

	_, err := runs.Run(t.Context(), jobRequest(0))

	require.NoError(t, err)
	assert.NotEmpty(t, hosted.spec.Command)

	refused := Programs{Hosts: hostOf(hosted), Here: func(string, string) (time.Duration, bool, error) { return 0, false, errFake }}

	_, err = refused.Run(t.Context(), jobRequest(0))
	require.ErrorIs(t, err, errFake)
}

func TestRun_AHostJobOnThisMachineWithNoFolderIsAnError(t *testing.T) {
	t.Parallel()

	_, err := Programs{Trees: treeFails{}, Here: here}.Run(t.Context(), jobRequest(0))

	require.ErrorIs(t, err, errFake)
}

func TestJoined_PutsStderrAfterStdoutOnItsOwnLine(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a\nb", joined("a", "b"))
	assert.Equal(t, "a\nb", joined("a\n", "b"))
	assert.Equal(t, "b", joined("", "b"))
	assert.Equal(t, "a", joined("a", ""))
}

func TestHereOf_IsTrueForThisMachineOnlyAndGivesItsMaxRun(t *testing.T) {
	t.Parallel()

	withBlock := localAndBox()
	withBlock.ClusterHosts[config.LocalHost] = &model.HostConfig{Local: true, MaxRun: time.Minute}
	cfg := config.Config{Projects: map[string]config.Project{"h": withBlock, "bare": localAndBox()}}

	limit, is, err := HereOf(cfg, "h", "")
	require.NoError(t, err)
	assert.True(t, is)
	assert.Equal(t, time.Minute, limit)

	limit, is, err = HereOf(cfg, "bare", config.LocalHost)
	require.NoError(t, err)
	assert.True(t, is)
	assert.Equal(t, config.DefaultLocalMaxRun, limit)

	_, is, err = HereOf(cfg, "h", "box")
	require.NoError(t, err)
	assert.False(t, is, "a run pinned to the cluster never runs here")

	_, _, err = HereOf(cfg, "h", "rogue")
	require.ErrorIs(t, err, model.ErrUndeclaredHost)

	_, err = OnCluster(withBlock.Project, config.LocalHost)
	require.ErrorIs(t, err, ErrNoHost, "no adapter serves this machine, with a block or without one")
}

func TestNew_AHostJobOfALocalProjectRunsHereWithTheJobEnvironment(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", BuildHost: config.LocalHost}}}}
	runs := New(cfg, Wiring{Trees: treeAt(t.TempDir()), JobEnv: []string{"PATH=/usr/bin:/bin", "MARK=job"}})

	request := jobRequest(0)
	request.Run = []string{"sh", "-c", `echo "$MARK"; echo note >&2; exit 3`}

	got, err := runs.Run(t.Context(), request)

	require.NoError(t, err)
	assert.Equal(t, Output{Stdout: "job\nnote\n", RC: 3}, got)
}
