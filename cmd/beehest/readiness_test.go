package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/readiness"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// plainEnforcer runs the command as it is, so a test reads what the check does with the output of a real shell. It counts the runs.
type plainEnforcer struct {
	fakeEnforcer
	runs  int
	err   error
	asked sandbox.Plan
	env   []string
}

func (p *plainEnforcer) Run(ctx context.Context, plan sandbox.Plan, _ int, cmd sandbox.Command) (int, error) {
	p.runs++
	p.asked, p.env = plan, cmd.Env
	if p.err != nil {
		return 0, p.err
	}

	run := exec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...) //nolint:gosec // the fake enforcer runs the command of the test
	run.Dir, run.Env, run.Stdout, run.Stderr = cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr

	var exit *exec.ExitError
	if err := run.Run(); errors.As(err, &exit) {
		return exit.ExitCode(), nil
	} else if err != nil {
		return 0, err
	}

	return 0, nil
}

func TestReadiness_GitRunsWithTheEnvironmentOfAnAgentStep(t *testing.T) {
	t.Parallel()

	project := sandboxedProject(model.SandboxOn, config.LocalHost)["p"]
	enforcer := &plainEnforcer{}
	checks := checksOf(t, adapters{}, project, enforcer, nil)
	checks.box.Developer = "/opt/developer"
	checks.env["GIT_CONFIG_GLOBAL"], checks.env["SSH_AUTH_SOCK"] = "/no/such/config", "/tmp/agent.sock"

	require.NoError(t, checks.git(t.Context(), "p", project.Project).Err)

	assert.Contains(t, enforcer.env, "GIT_CONFIG_GLOBAL=/dev/null")
	assert.Contains(t, enforcer.env, "GIT_CONFIG_NOSYSTEM=1")
	assert.NotContains(t, enforcer.env, "SSH_AUTH_SOCK=/tmp/agent.sock")
	assert.Equal(t, "/opt/developer", enforcer.asked.Developer, "the shims of Apple run")
}

// proberHost is a build host that answers a probe with out and err, and records the script.
type proberHost struct {
	host.Host
	out     string
	err     error
	scripts []string
}

func (p *proberHost) Probe(_ context.Context, script string) (string, error) {
	p.scripts = append(p.scripts, script)

	return p.out, p.err
}

// remoteProject is the project p with a build host "b" of the provider "fake".
func remoteProject(needs ...string) config.Project {
	return config.Project{Project: model.Project{Name: "p", BuildHost: "b", Host: &model.HostConfig{Provider: "fake"}, Sandbox: model.SandboxOff, Needs: model.Needs{Programs: needs}}}
}

func tableWith(built host.Host, err error) adapters {
	return adapters{hosts: map[model.HostProvider]hostAdapter{"fake": {build: func(model.Project) (host.Host, error) { return built, err }}}}
}

// checksOf returns the checks over the project p, whose sandbox runs under e.
func checksOf(t *testing.T, table adapters, project config.Project, e sandbox.Enforcer, none error) *readinessChecks {
	t.Helper()

	box := sandboxFor(t, e, none)
	box.Projects = map[string]config.Project{"p": project}

	return newReadiness(table, box)
}

func TestReadiness_TheProgramsOfABuildHostAreReadOnThatHost(t *testing.T) {
	t.Parallel()

	remote := &proberHost{out: "beehest-missing yq\nbeehest-checked\n"}
	project := remoteProject("yq")

	finding := checksOf(t, tableWith(remote, nil), project, nil, nil).programs(t.Context(), "p", project.Project, "b")

	require.ErrorIs(t, finding.Err, readiness.ErrMissing)
	require.ErrorContains(t, finding.Err, `yq not on the PATH of the gate on the build host "b"`)
	assert.Equal(t, `programs of the gate of p on the build host "b"`, finding.Name)
	require.Len(t, remote.scripts, 1)
}

func TestReadiness_ABuildHostThatGivesNoAnswerIsNeverAPass(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		table adapters
		want  error
	}{
		"the probe fails":             {tableWith(&proberHost{err: errors.New("not reached")}, nil), readiness.ErrNotChecked},
		"the host cannot be built":    {tableWith(nil, errors.New("bad block")), readiness.ErrNotChecked},
		"the provider runs no script": {tableWith(struct{ host.Host }{}, nil), readiness.ErrUnsupported},
	} {
		project := remoteProject("yq")

		finding := checksOf(t, test.table, project, nil, nil).programs(t.Context(), "p", project.Project, "b")

		require.ErrorIs(t, finding.Err, test.want, name)
		require.NotErrorIs(t, finding.Err, readiness.ErrMissing, name)
	}
}

func TestReadiness_TheProgramsOfThisMachineAreReadAsTheGateRuns(t *testing.T) {
	t.Parallel()

	for _, mode := range []model.SandboxMode{model.SandboxOn, model.SandboxOff} {
		project := config.Project{Project: model.Project{Name: "p", BuildHost: config.LocalHost, Sandbox: mode, Needs: model.Needs{Programs: []string{"beehest-no-such-program"}}}}
		enforcer := &plainEnforcer{}

		finding := checksOf(t, adapters{}, project, enforcer, nil).programs(t.Context(), "p", project.Project, config.LocalHost)

		require.ErrorIs(t, finding.Err, readiness.ErrMissing, mode)
		assert.Equal(t, mode == model.SandboxOn, enforcer.runs == 1, "the gate sandbox runs the script only when the gate runs in it")
	}
}

func TestReadiness_GitIsStartedInTheSandboxOfTheProject(t *testing.T) {
	t.Parallel()

	project := sandboxedProject(model.SandboxOn, config.LocalHost)["p"]

	require.NoError(t, checksOf(t, adapters{}, project, &plainEnforcer{}, nil).git(t.Context(), "p", project.Project).Err)

	err := checksOf(t, adapters{}, project, &plainEnforcer{err: errors.New("no namespace")}, nil).git(t.Context(), "p", project.Project).Err
	require.ErrorIs(t, err, readiness.ErrNotChecked, "a sandbox that does not start proves nothing")
	require.ErrorContains(t, err, "no namespace")

	err = checksOf(t, adapters{}, project, nil, sandbox.ErrUnavailable).git(t.Context(), "p", project.Project).Err
	require.ErrorIs(t, err, readiness.ErrUnsupported)
}

func TestReadiness_TheNoteNamesTheFailureAndAPassIsKeptForTheRun(t *testing.T) {
	t.Parallel()

	remote := &proberHost{out: "beehest-missing yq\nbeehest-checked\n"}
	checks := checksOf(t, tableWith(remote, nil), remoteProject("yq"), nil, sandbox.ErrUnavailable)

	note := checks.note(t.Context(), "r1", "p", true)
	assert.Contains(t, note, "programs of the gate of p")
	assert.Contains(t, note, "The step did not start.")
	assert.NotContains(t, note, "git in the sandbox", "a check that cannot run here does not stop a step")

	remote.out = "beehest-checked\n"

	require.Empty(t, checks.note(t.Context(), "r1", "p", true), "a failure is checked again")
	require.Empty(t, checks.note(t.Context(), "r1", "p", true))
	assert.Len(t, remote.scripts, 2, "a pass is kept for the run")

	require.Empty(t, checks.note(t.Context(), "r2", "p", false))
	assert.Len(t, remote.scripts, 3)
}

func TestReadiness_AStepOfAProjectThatNamesNoProgramAndRunsNoSandboxIsNotChecked(t *testing.T) {
	t.Parallel()

	steps := agents{before: checksOf(t, tableWith(nil, errors.New("never built")), remoteProject(), nil, nil)}

	assert.Empty(t, steps.readinessNote(t.Context(), flow.AgentRequest{Run: "r", Project: "p"}))
	assert.Empty(t, agents{}.readinessNote(t.Context(), flow.AgentRequest{}))
}

func TestReadiness_DoctorChecksEveryHostOfEveryProject(t *testing.T) {
	t.Parallel()

	remote := &proberHost{out: "beehest-checked\n"}
	two := remoteProject("yq")
	two.BuildHosts = []string{"b", "c"}

	found := doctorReadiness(tableWith(remote, nil))(t.Context(), map[string]config.Project{"p": two, "none": remoteProject()})

	names := make([]string, len(found))
	for i, finding := range found {
		names[i] = finding.Name
		require.NoError(t, finding.Err)
	}

	assert.Equal(t, []string{`programs of the gate of p on the build host "b"`, `programs of the gate of p on the build host "c"`}, names)
}

func TestReadiness_DoctorStartsGitForEachProjectWithASandbox(t *testing.T) {
	t.Parallel()

	found := doctorReadiness(adapters{})(t.Context(), map[string]config.Project{"p": sandboxedProject(model.SandboxOn, config.LocalHost)["p"]})

	require.Len(t, found, 1)
	assert.Equal(t, "git in the sandbox of p", found[0].Name)
}

func TestReadiness_ACheckWithNoTemporaryFolderIsNotAPass(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "absent"))

	err := inEmptyFolder(func(string) error { return nil })

	require.ErrorIs(t, err, readiness.ErrNotChecked)
}

func TestReadiness_GitReadsWhatAnAgentStepReadsOutsideTheHomeFolder(t *testing.T) {
	t.Parallel()

	project := sandboxedProject(model.SandboxOn, config.LocalHost)["p"]
	project.SandboxRead = []string{"~/own"}
	enforcer := &plainEnforcer{}
	checks := checksOf(t, adapters{}, project, enforcer, nil)
	home, err := checks.box.Home()
	require.NoError(t, err)

	inHome, outside := filepath.Join(home, "bin"), t.TempDir()
	require.NoError(t, os.MkdirAll(inHome, 0o700))
	checks.env["PATH"] = strings.Join([]string{inHome, outside, checks.env["PATH"]}, string(os.PathListSeparator))

	require.NoError(t, checks.git(t.Context(), "p", project.Project).Err)

	assert.Contains(t, enforcer.asked.Read, outside)
	assert.Contains(t, enforcer.asked.Read, filepath.Join(home, "own"))
	assert.Contains(t, enforcer.asked.Read, "/usr")
	assert.NotContains(t, enforcer.asked.Read, inHome)
	assert.NotContains(t, enforcer.asked.Read, home)
}

func TestReadiness_AGitCheckThatCannotBeMadeIsNotAPass(t *testing.T) {
	t.Parallel()

	project := sandboxedProject(model.SandboxOn, config.LocalHost)["p"]
	for name, test := range map[string]struct {
		change func(*readinessChecks)
		want   error
	}{
		"no git on the PATH": {func(p *readinessChecks) { p.env["PATH"] = t.TempDir() }, readiness.ErrSandboxGit},
		"no home folder":     {func(p *readinessChecks) { p.box.Home = func() (string, error) { return "", errors.New("no HOME") } }, readiness.ErrNotChecked},
	} {
		checks := checksOf(t, adapters{}, project, &plainEnforcer{}, nil)
		test.change(checks)

		require.ErrorIs(t, checks.git(t.Context(), "p", project.Project).Err, test.want, name)
	}
}

func TestReadiness_AGateSandboxThatDoesNotStartNamesNoMissingProgram(t *testing.T) {
	t.Parallel()

	project := config.Project{Project: model.Project{Name: "p", BuildHost: config.LocalHost, Sandbox: model.SandboxOn, Needs: model.Needs{Programs: []string{"sh"}}}}

	err := checksOf(t, adapters{}, project, &plainEnforcer{err: errors.New("no namespace")}, nil).programs(t.Context(), "p", project.Project, config.LocalHost).Err

	require.ErrorIs(t, err, readiness.ErrNotChecked)
	require.ErrorContains(t, err, "no namespace")
	require.NotContains(t, err.Error(), "needs.setup", "the sandbox is at fault, not the setup text of the project")
}
