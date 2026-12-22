package program

import (
	"context"
	"log/slog"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

func emptyConfig() config.Config { return config.Config{} }

// clusterProject is a project on two clusters whose build host is gpu.
func clusterProject(credentials model.HostCredentials) config.Project {
	return config.Project{Project: model.Project{
		Name: "h", BuildHost: "gpu", BuildHosts: []string{"gpu", "gpu-b"},
		Host: &model.HostConfig{Provider: "fake", Credentials: credentials},
	}}
}

func TestBuildHostOf_BuildsTheHostOfTheProjectOnlyWhenItHasOne(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: map[string]config.Project{"bare": {}}}
	build := func(model.Project) (host.Host, error) { return &fakeHost{}, nil }

	_, err := BuildHostOf(cfg, build, "zzz", "")
	require.ErrorIs(t, err, ErrUnknownProject)
	require.ErrorContains(t, err, `"zzz"`)

	_, err = BuildHostOf(cfg, build, "bare", "")
	require.ErrorIs(t, err, ErrNoHost)
}

func TestBuildHostOf_BuildsTheClusterThatTheRunChoseAndRefusesOneThatTheProjectDoesNotDeclare(t *testing.T) {
	t.Parallel()

	var built []string

	hosted := &fakeHost{}
	cfg := config.Config{Projects: map[string]config.Project{"h": clusterProject("")}}
	build := func(project model.Project) (host.Host, error) {
		built = append(built, project.BuildHost)

		return hosted, nil
	}

	got, err := BuildHostOf(cfg, build, "h", "gpu-b")
	require.NoError(t, err)
	assert.Same(t, hosted, got)

	_, err = BuildHostOf(cfg, build, "h", "")
	require.NoError(t, err)

	assert.Equal(t, []string{"gpu-b", "gpu"}, built, "the adapter builds the cluster that was chosen; no choice builds the build host")

	_, err = BuildHostOf(cfg, build, "h", "rogue")
	require.ErrorIs(t, err, model.ErrUndeclaredHost, "a cluster that the project does not declare is refused")
	assert.Len(t, built, 2, "the adapter built nothing for it")

	_, err = BuildHostOf(cfg, func(model.Project) (host.Host, error) { return nil, errFake }, "h", "")
	require.ErrorIs(t, err, errFake, "a host that cannot be built is an error")
}

func TestDeclaredHostOf_GivesTheClusterOfTheRunOrRefusesOneThatTheProjectFileDoesNotDeclare(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: map[string]config.Project{"h": clusterProject("")}}

	_, err := DeclaredHostOf(cfg, "zzz", "")
	require.ErrorIs(t, err, ErrUnknownProject)

	chosen, err := DeclaredHostOf(cfg, "h", "gpu-b")
	require.NoError(t, err)
	assert.Equal(t, "gpu-b", chosen)

	chosen, err = DeclaredHostOf(cfg, "h", "")
	require.NoError(t, err)
	assert.Equal(t, "gpu", chosen, "an empty choice is the build host")

	_, err = DeclaredHostOf(cfg, "h", "rogue")
	require.ErrorIs(t, err, model.ErrUndeclaredHost)
}

func TestNoneHostsOf_PassesOnlyAProjectThatDeclaresItsHostWithNoCredentials(t *testing.T) {
	t.Parallel()

	refusals := map[string]config.Config{
		"an unknown project":           {Projects: map[string]config.Project{}},
		"a project with no host block": {Projects: map[string]config.Project{"h": {Project: model.Project{Name: "h"}}}},
		"a host with no key":           {Projects: map[string]config.Project{"h": clusterProject("")}},
		"a host block of this machine": {Projects: map[string]config.Project{"h": {Project: model.Project{
			Name: "h", BuildHost: config.LocalHost, Host: &model.HostConfig{Local: true},
		}}}},
	}

	for name, cfg := range refusals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			checked := false
			err := NoneHostsOf(cfg, func(context.Context, model.Project) error { checked = true; return nil })(t.Context(), "h")

			require.Error(t, err)
			assert.False(t, checked, "the refusal runs no credential check")
		})
	}

	_, unknown := refusals["an unknown project"].Projects["h"]
	require.False(t, unknown)
	require.ErrorIs(t, NoneHostsOf(refusals["an unknown project"], nil)(t.Context(), "h"), ErrUnknownProject)
	require.ErrorIs(t, NoneHostsOf(refusals["a host with no key"], nil)(t.Context(), "h"), ErrNoNoneHost)
	require.ErrorIs(t, NoneHostsOf(refusals["a project with no host block"], nil)(t.Context(), "h"), ErrNoNoneHost)
	require.ErrorIs(t, NoneHostsOf(refusals["a host block of this machine"], nil)(t.Context(), "h"), ErrNoNoneHost)
}

func TestNoneHostsOf_RunsTheCredentialCheckOfTheProjectAndReturnsItsAnswer(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: map[string]config.Project{"h": clusterProject(model.HostCredentialsNone)}}

	var checked []string

	pass := func(_ context.Context, project model.Project) error {
		checked = append(checked, project.Name)

		return nil
	}

	require.NoError(t, NoneHostsOf(cfg, pass)(t.Context(), "h"))
	assert.Equal(t, []string{"h"}, checked)

	require.ErrorIs(t, NoneHostsOf(cfg, func(context.Context, model.Project) error { return errFake })(t.Context(), "h"), errFake)
}

func TestLocalRunner_RunsAProgramWithTheEnvironmentOfTheProcessAndGitWithTheHooksOffInTheClones(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	initRepo(t, repo)

	runner := LocalRunner(func(string) bool { return true }, gitexec.NewRepositories(t.TempDir()))

	assert.Equal(t, proc.ExecRunner{Binary: "sh", Dir: "/tree", Timeout: time.Second, Job: true}, runner("p", "sh", "/tree", time.Second), "a program that is not git runs as it is")

	pinned := runner("p", "git", repo, 0).Run(t.Context(), []string{"rev-parse", "HEAD"})
	require.ErrorIs(t, pinned.SetupErr, gitexec.ErrUnknownRepository, "a project with a repository runs git only in a clone of its repositories")

	plain := LocalRunner(func(string) bool { return false }, gitexec.NewRepositories(t.TempDir()))("p", "git", repo, 0).Run(t.Context(), []string{"rev-parse", "--is-inside-work-tree"})
	require.NoError(t, plain.SetupErr)
	assert.Equal(t, "true", strings.TrimSpace(plain.Stdout), "a project with no repository runs git in its own folder")
}

func TestNew_BuildsTheProgramsOverTheWiring(t *testing.T) {
	t.Parallel()

	hosted := &fakeHost{}
	cfg := config.Config{Projects: map[string]config.Project{"h": clusterProject("")}}
	repo := t.TempDir()
	initRepo(t, repo)

	asked := ""
	runs := New(cfg, Wiring{
		Trees: treeAt("/tree"), Repos: t.TempDir(), Repository: func(string) bool { return false },
		Disk:    func(_ context.Context, project string) error { asked = project; return errFake },
		Sandbox: Sandbox{Applies: func(string, bool) bool { return true }},
		Host:    func(model.Project) (host.Host, error) { return hosted, nil },
	})

	dir, err := runs.Trees.Path(t.Context(), "h", "1")
	require.NoError(t, err)
	assert.Equal(t, "/tree", dir)
	require.ErrorIs(t, runs.CheckDisk(t.Context(), "h"), errFake)
	assert.Equal(t, "h", asked)
	assert.True(t, runs.Sandbox.Applies("h", false))

	got, err := runs.Hosts("h", "gpu-b")
	require.NoError(t, err)
	assert.Same(t, hosted, got)

	chosen, err := runs.Resolve("h", "gpu-b")
	require.NoError(t, err)
	assert.Equal(t, "gpu-b", chosen)

	_, err = runs.Resolve("h", "rogue")
	require.ErrorIs(t, err, model.ErrUndeclaredHost)

	assert.Equal(t, proc.ExecRunner{Binary: "sh"}, runs.Exec(proc.ExecRunner{Binary: "sh"}), "a command step runs the spec it is given")

	out, err := runs.Git(t.Context(), "h", repo, time.Minute, "git rev-parse", "rev-parse", "--is-inside-work-tree")
	require.NoError(t, err)
	assert.Equal(t, "true", out, "the local runner of the programs runs git in the repository folder of the wiring")
}

func TestNew_BuildsTheHostOfTheClusterThatTheRunChose(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: map[string]config.Project{"h": clusterProject("")}}
	built := ""
	runs := New(cfg, Wiring{Host: func(project model.Project) (host.Host, error) {
		built = project.BuildHost
		return &fakeHost{}, nil
	}})

	_, err := runs.Hosts("h", "gpu-b")
	require.NoError(t, err)
	assert.Equal(t, "gpu-b", built, "the host table builds the cluster that the run chose")

	_, err = runs.Hosts("h", "")
	require.NoError(t, err)
	assert.Equal(t, "gpu", built, "a run that chose none gets the default cluster of the project")
}

// initRepo makes dir a git repository.
func initRepo(t *testing.T, dir string) {
	t.Helper()

	result := gitexec.New(dir, time.Minute).Run(t.Context(), []string{"init", "-q"})
	require.NoError(t, result.SetupErr)
	require.Zero(t, result.ExitCode, result.Stderr)
}

func TestNew_TheExecRunnerCarriesTheReapSetting(t *testing.T) {
	t.Parallel()

	cfg := config.Config{}
	cfg.Agents.ReapLeftovers = true

	spec := proc.ExecRunner{Binary: "sh", Dir: "/tree", Timeout: time.Minute, Only: []string{"A=1"}, MaxNewProcesses: 3}
	got, ok := New(cfg, Wiring{Scope: func() error { return nil }}).Exec(spec).(proc.ExecRunner)
	require.True(t, ok, "a command step runs the ExecRunner it is given")

	want := spec
	want.Reap = true
	assert.Equal(t, want, got, "the setting turns Reap on and leaves every other field of the spec as it was")
}

func TestNew_TheExecRunnerKeepsReapOffWhenTheSettingIsOff(t *testing.T) {
	t.Parallel()

	cfg := config.Config{}
	cfg.Agents.ReapLeftovers = false

	spec := proc.ExecRunner{Binary: "sh", Reap: true}
	probed := 0
	scope := func() error {
		probed++

		return nil
	}

	got, ok := New(cfg, Wiring{Scope: scope}).Exec(spec).(proc.ExecRunner)
	require.True(t, ok, "a command step runs the ExecRunner it is given")
	assert.False(t, got.Reap, "with the setting off the step keeps the process group kill only")
	assert.Zero(t, probed, "with the setting off no scope is tested")
}

func TestNew_AHostWithNoUserScopeKeepsTheProcessGroupKillAndWarnsOnce(t *testing.T) {
	t.Parallel()

	var logged strings.Builder

	logger := slog.New(slog.NewTextHandler(&logged, nil))

	cfg := config.Config{}
	cfg.Agents.ReapLeftovers = true

	probed := 0
	scope := func() error {
		probed++

		return errFake
	}
	programs := New(cfg, Wiring{Scope: scope, Log: func() *slog.Logger { return logger }})

	for range 2 {
		got, ok := programs.Exec(proc.ExecRunner{Binary: "sh"}).(proc.ExecRunner)
		require.True(t, ok, "a command step runs the ExecRunner it is given")
		assert.False(t, got.Reap, "a host with no user scope keeps the process group kill, so a step that ran before the setting still runs")
	}

	assert.Equal(t, 1, probed, "the scope is tested once for the process")
	assert.Equal(t, 1, strings.Count(logged.String(), "agents.reap_leftovers"), "one warning names the key")
	assert.Contains(t, logged.String(), errFake.Error(), "the warning holds the cause")
}

func TestNew_WithNoProbeGivenTheProbeOfTheProcPackageDecides(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")

	cfg := config.Config{}
	cfg.Agents.ReapLeftovers = true

	got, ok := New(cfg, Wiring{}).Exec(proc.ExecRunner{Binary: "sh"}).(proc.ExecRunner)
	require.True(t, ok, "a command step runs the ExecRunner it is given")
	assert.Equal(t, runtime.GOOS != "linux", got.Reap, "on Linux a runtime folder with no user bus has no scope, so the step keeps the process group kill; elsewhere there is no scope to test")
}
