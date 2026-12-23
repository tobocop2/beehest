package main

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/readiness"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// plainEnforcer runs the command as it is, so a test reads what the check does with the output of a real shell. It counts the runs.
type plainEnforcer struct {
	fakeEnforcer
	runs int
	err  error
}

func (p *plainEnforcer) Run(ctx context.Context, _ sandbox.Plan, _ int, cmd sandbox.Command) (int, error) {
	p.runs++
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

// proberHost is a build host that lacks the programs of missing, or answers a probe with err. It counts the probes.
type proberHost struct {
	host.Host
	missing string
	err     error
	probes  int
}

var readinessMark = regexp.MustCompile(`beehest-[A-Z2-7]{20,}`)

func (p *proberHost) Probe(_ context.Context, script string) (string, error) {
	p.probes++

	return "\n" + readinessMark.FindString(script) + " " + p.missing + "\n", p.err
}

// remoteProject is the project p with a build host "b" of the provider "fake".
func remoteProject(needs ...string) config.Project {
	return config.Project{Project: model.Project{Name: "p", BuildHost: "b", Host: &model.HostConfig{Provider: "fake"}, Sandbox: model.SandboxOff, Needs: model.Needs{Programs: needs}}}
}

func tableWith(built host.Host, err error) adapters {
	return adapters{hosts: map[model.HostProvider]hostAdapter{"fake": {build: func(model.Project) (host.Host, error) { return built, err }}}}
}

// warnings collects the lines that the steps of a test show the user.
type warnings struct{ lines []string }

// step is a request for a step of the run in the project p, whose warnings go to w.
func (w *warnings) step(run string) flow.AgentRequest {
	return flow.AgentRequest{Run: run, Project: "p", Warn: func(_ context.Context, text string) { w.lines = append(w.lines, text) }}
}

// checksOf returns the checks over the project p, whose gate sandbox runs under e.
func checksOf(t *testing.T, table adapters, project config.Project, e sandbox.Enforcer) *readinessChecks {
	t.Helper()

	box := sandboxFor(t, e, nil)
	box.Projects = map[string]config.Project{"p": project}

	return newReadiness(table, box)
}

func TestReadiness_TheProgramsOfABuildHostAreReadOnThatHost(t *testing.T) {
	t.Parallel()

	remote := &proberHost{missing: "yq"}
	project := remoteProject("yq")

	finding := checksOf(t, tableWith(remote, nil), project, nil).programs(t.Context(), "p", project.Project, "b")

	require.ErrorIs(t, finding.Err, readiness.ErrMissing)
	require.ErrorContains(t, finding.Err, `yq not on the PATH of the gate on the build host "b"`)
	assert.Equal(t, `programs of the gate of p on the build host "b"`, finding.Name)
	assert.Equal(t, 1, remote.probes)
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

		finding := checksOf(t, test.table, project, nil).programs(t.Context(), "p", project.Project, "b")

		require.ErrorIs(t, finding.Err, test.want, name)
		require.NotErrorIs(t, finding.Err, readiness.ErrMissing, name)
	}
}

func TestReadiness_TheProgramsOfThisMachineAreReadAsTheGateRuns(t *testing.T) {
	t.Parallel()

	for _, mode := range []model.SandboxMode{model.SandboxOn, model.SandboxOff} {
		project := config.Project{Project: model.Project{Name: "p", BuildHost: config.LocalHost, Sandbox: mode, Needs: model.Needs{Programs: []string{"beehest-no-such-program"}}}}
		enforcer := &plainEnforcer{}

		finding := checksOf(t, adapters{}, project, enforcer).programs(t.Context(), "p", project.Project, config.LocalHost)

		require.ErrorIs(t, finding.Err, readiness.ErrMissing, mode)
		assert.Equal(t, mode == model.SandboxOn, enforcer.runs == 1, "the gate sandbox runs the script only when the gate runs in it")
	}
}

func TestReadiness_AGateSandboxThatDoesNotStartNamesNoMissingProgram(t *testing.T) {
	t.Parallel()

	project := config.Project{Project: model.Project{Name: "p", BuildHost: config.LocalHost, Sandbox: model.SandboxOn, Needs: model.Needs{Programs: []string{"sh"}}}}

	err := checksOf(t, adapters{}, project, &plainEnforcer{err: errors.New("no namespace")}).programs(t.Context(), "p", project.Project, config.LocalHost).Err

	require.ErrorIs(t, err, readiness.ErrNotChecked)
	require.ErrorContains(t, err, "no namespace")
	require.NotContains(t, err.Error(), "needs.setup", "the sandbox is at fault, not the setup text of the project")
}

func TestReadiness_AMissingProgramStopsTheStepAndAPassIsKeptForTheRun(t *testing.T) {
	t.Parallel()

	var shown warnings

	remote := &proberHost{missing: "yq"}
	checks := checksOf(t, tableWith(remote, nil), remoteProject("yq"), nil)

	note := checks.note(t.Context(), shown.step("r1"), agent.Spec{})
	assert.Contains(t, note, "programs of the gate of p")
	assert.Contains(t, note, "yq not on the PATH")
	assert.Contains(t, note, "The step did not start.")

	remote.missing = ""

	require.Empty(t, checks.note(t.Context(), shown.step("r1"), agent.Spec{}), "a failure is checked again")
	require.Empty(t, checks.note(t.Context(), shown.step("r1"), agent.Spec{}))
	assert.Equal(t, 2, remote.probes, "a pass is kept for the run")

	require.Empty(t, checks.note(t.Context(), shown.step("r2"), agent.Spec{}))
	assert.Equal(t, 3, remote.probes)
}

func TestReadiness_AHostThatDoesNotAnswerIsOneLineAndIsCheckedAgainAtTheNextStep(t *testing.T) {
	t.Parallel()

	var shown warnings

	remote := &proberHost{err: errors.New("the ssh link dropped")}
	checks := checksOf(t, tableWith(remote, nil), remoteProject("yq"), nil)

	require.Empty(t, checks.note(t.Context(), shown.step("r1"), agent.Spec{}), "the step does not need the host yet")

	require.Len(t, shown.lines, 1)
	assert.Contains(t, shown.lines[0], "not checked")
	assert.Contains(t, shown.lines[0], "the ssh link dropped")

	remote.err, remote.missing = nil, "yq"

	assert.Contains(t, checks.note(t.Context(), shown.step("r1"), agent.Spec{}), "yq not on the PATH", "the next step checks again and stops")
}

func TestReadiness_AStepOfAProjectThatNamesNoProgramAndRunsNoSandboxIsNotChecked(t *testing.T) {
	t.Parallel()

	steps := agents{before: checksOf(t, tableWith(nil, errors.New("never built")), remoteProject(), nil)}

	assert.Empty(t, steps.readinessNote(t.Context(), request(), model.Runner{}, "", nil, stepReady{}))
	assert.Empty(t, agents{}.readinessNote(t.Context(), request(), model.Runner{}, "", nil, stepReady{}))
}

func TestReadiness_ATimeLimitOrACancelIsNamedAsTheCause(t *testing.T) {
	t.Parallel()

	const limit = 50 * time.Millisecond

	project := sandboxedProject(model.SandboxOn, config.LocalHost)["p"]
	checks := checksOf(t, adapters{}, project, &plainEnforcer{})
	stopped, cancel := context.WithCancel(t.Context())
	cancel()

	spec := confinedStep(t, startsPlain{})
	for name, run := range map[string]readiness.Shell{
		"plain": plainShell(t.TempDir(), limit), "gate": checks.gateShell("p", t.TempDir(), limit), "step": stepShell(spec, limit),
	} {
		_, err := run(t.Context(), "exec sleep 20")
		require.ErrorIs(t, err, context.DeadlineExceeded, name)
		require.ErrorContains(t, err, "the time limit of 50ms", name)

		_, err = run(stopped, "true")
		require.ErrorIs(t, err, context.Canceled, name)
	}
}

// startsPlain is an enforcer that starts the command as it is.
type startsPlain struct{}

func (startsPlain) Name() string { return "plain" }
func (startsPlain) Check() error { return nil }

func (startsPlain) Run(context.Context, sandbox.Plan, int, sandbox.Command) (int, error) {
	return 0, errors.ErrUnsupported
}

func (startsPlain) Start(ctx context.Context, _ sandbox.Plan, _ int, cmd sandbox.Command) (*exec.Cmd, error) {
	run := exec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...) //nolint:gosec // the fake enforcer runs the command of the test
	run.Dir, run.Env, run.Stdout, run.Stderr = cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr

	return run, run.Start()
}

// confinedStep is a step of a CLI that beehest confines, under e, whose shell is bash. Its PATH holds the CLI and the programs of the system.
func confinedStep(t *testing.T, e sandbox.Enforcer) agent.Spec {
	t.Helper()

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "fakecli"), "#!/bin/sh\n"))

	return agent.Spec{
		Adapter: launchingAdapter{}, Runner: model.Runner{Name: "main", Agent: "fake"}, Dir: t.TempDir(), Enforcer: e, Sandbox: &agent.SandboxPlan{},
		Env: map[string]string{"PATH": strings.Join([]string{bin, "/usr/bin", "/bin"}, string(os.PathListSeparator)), "SHELL": "/bin/bash"},
	}
}

// launchingAdapter is a confiningAdapter with a launch that adds nothing.
type launchingAdapter struct{ confiningAdapter }

func (launchingAdapter) Sandbox(agent.SandboxPlan, agent.LaunchInput) agent.Launch {
	return agent.Launch{}
}

// withFirstGit puts a git that starts the one of the machine in the folder dir, and dir first on the PATH of the step.
func withFirstGit(t *testing.T, spec agent.Spec, dir string) {
	t.Helper()

	require.NoError(t, exectest.Write(filepath.Join(dir, "git"), "#!/bin/sh\nexec /usr/bin/git \"$@\"\n"))
	spec.Env["PATH"] = dir + string(os.PathListSeparator) + spec.Env["PATH"]
}

func TestReadiness_AConfinedStepWithAGitThatItsPlanClosesDoesNotStart(t *testing.T) {
	t.Parallel()

	enforcer, err := gitreads.ChooseEnforcer(map[string]string{"linux": "landlock", "darwin": "seatbelt"}[runtime.GOOS])
	if err != nil {
		t.Skipf("no enforcer runs here: %v", err)
	}

	spec, dir := confinedStep(t, enforcer), t.TempDir()
	spec.Sandbox.Work = spec.Dir
	withFirstGit(t, spec, dir)

	var shown warnings

	checks := checksOf(t, tableWith(nil, nil), remoteProject(), nil)

	note := checks.note(t.Context(), shown.step("r1"), spec)
	assert.Contains(t, note, "git in the sandbox of p for the agent fake")
	assert.Contains(t, note, "to sandbox_read in the project file")
	assert.Contains(t, note, "The step did not start.")

	spec.Sandbox.Read = []string{dir}

	assert.Empty(t, checks.note(t.Context(), shown.step("r1"), spec), "the plan of the step opens the folder")
}

func TestReadiness_AClaudeStepIsNeverStoppedForAGitAndSaysOnceThatOneInTheHomeFolderIsClosed(t *testing.T) {
	t.Parallel()

	var shown warnings

	checks := checksOf(t, tableWith(nil, nil), remoteProject(), nil)
	home, err := checks.box.Home()
	require.NoError(t, err)

	inHome, outside := filepath.Join(home, "bin"), t.TempDir()
	require.NoError(t, os.MkdirAll(inHome, 0o700))

	step := func(first string, read ...string) agent.Spec {
		spec := confinedStep(t, nil)
		spec.Adapter, spec.Sandbox.Read = outerAdapter{}, read
		withFirstGit(t, spec, first)

		return spec
	}

	require.Empty(t, checks.note(t.Context(), shown.step("outside"), step(outside)))
	require.Empty(t, checks.note(t.Context(), shown.step("opened"), step(inHome, inHome)))
	require.Empty(t, shown.lines, "the sandbox of the CLI reads both")

	linked := step(outside)
	require.NoError(t, os.Symlink(filepath.Join(outside, "git"), filepath.Join(home, "git")))
	linked.Env["PATH"] = home + string(os.PathListSeparator) + linked.Env["PATH"]
	require.ErrorIs(t, gitOf(t.Context(), home, linked), readiness.ErrGitDoubt, "the shell cannot see the link")

	linked.Sandbox.Read = []string{filepath.Join(home, "git")}
	require.NoError(t, gitOf(t.Context(), home, linked), "sandbox_read can name the file")

	for range 2 {
		require.Empty(t, checks.note(t.Context(), shown.step("closed"), step(inHome)))
	}

	require.Len(t, shown.lines, 1, "one line for the run")
	assert.Contains(t, shown.lines[0], "git can fail in an agent step")
	assert.Contains(t, shown.lines[0], "to sandbox_read in the project file")
}

func TestReadiness_AGitCheckThatCannotBeMadeStopsNoStep(t *testing.T) {
	t.Parallel()

	noSandbox := confinedStep(t, nil)
	noSandbox.Adapter = lineAdapter{}
	require.ErrorIs(t, gitOf(t.Context(), "/home/me", noSandbox), readiness.ErrUnsupported)

	noGit := confinedStep(t, nil)
	noGit.Env["PATH"] = t.TempDir()
	require.ErrorIs(t, gitOf(t.Context(), "/home/me", noGit), readiness.ErrGitDoubt)

	var shown warnings

	checks := checksOf(t, tableWith(nil, nil), remoteProject(), nil)
	checks.box.Home = func() (string, error) { return "", errors.New("no HOME") }

	require.Empty(t, checks.note(t.Context(), shown.step("r"), confinedStep(t, nil)))
	require.Len(t, shown.lines, 1)
	assert.Contains(t, shown.lines[0], "no HOME")
}

func TestReadiness_TheStepIsCheckedWithItsOwnPlanAndEnforcer(t *testing.T) {
	t.Parallel()

	r := confiningRig(t, "")
	r.f.agents.enforcer = func(string) (sandbox.Enforcer, error) { return startsPlain{}, nil }
	r.f.agents.before = checksOf(t, tableWith(nil, nil), remoteProject(), nil)

	var shown warnings

	ready := stepReady{box: &agent.SandboxPlan{Read: []string{"/srv"}}, enforcer: startsPlain{}, folder: "/login"}
	r.f.agents.env = confinedStep(t, nil).Env

	require.Empty(t, r.f.agents.readinessNote(t.Context(), shown.step("r1"), model.Runner{Name: "main", Agent: "fake"}, t.TempDir(), launchingAdapter{}, ready))
	assert.Empty(t, shown.lines, "git starts under the enforcer of the step")
}

func TestReadiness_DoctorChecksEveryHostOfEveryProject(t *testing.T) {
	t.Parallel()

	two := remoteProject("yq")
	two.BuildHosts = []string{"b", "c"}

	found := doctorReadiness(tableWith(&proberHost{}, nil))(t.Context(), config.Config{Projects: map[string]config.Project{"p": two, "none": remoteProject()}})

	names := make([]string, len(found))
	for i, finding := range found {
		names[i] = finding.Name
		require.NoError(t, finding.Err)
	}

	assert.Equal(t, []string{`programs of the gate of p on the build host "b"`, `programs of the gate of p on the build host "c"`}, names)
}

func TestReadiness_DoctorChecksGitForEachKindOfRunnerOfTheConfig(t *testing.T) {
	t.Parallel()

	table := adapters{agents: map[model.Agent]agentAdapter{
		"own":  {build: func() agent.Adapter { return outerAdapter{} }},
		"none": {build: func() agent.Adapter { return lineAdapter{} }},
	}}
	cfg := config.Config{
		Projects: map[string]config.Project{"p": sandboxedProject(model.SandboxOn, config.LocalHost)["p"]},
		Runners:  []model.Runner{{Name: "a", Agent: "own"}, {Name: "b", Agent: "own"}, {Name: "c", Agent: "none"}},
	}

	found := doctorReadiness(table)(t.Context(), cfg)

	require.Len(t, found, 2)
	assert.Equal(t, "git in the sandbox of p for the agent own", found[0].Name)
	assert.Equal(t, "git in the sandbox of p for the agent none", found[1].Name)
	require.ErrorIs(t, found[1].Err, readiness.ErrUnsupported)
}

func TestReadiness_DoctorSaysWhyAStepOfARunnerHasNoSandboxToCheck(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	steps := agents{
		projects: map[string]config.Project{"p": sandboxedProject(model.SandboxOn, config.LocalHost)["p"]},
		adapter:  func(model.Agent) agent.Adapter { return launchingAdapter{} },
		env:      confinedStep(t, nil).Env,
		home:     func() (string, error) { return home, nil },
		enforcer: func(string) (sandbox.Enforcer, error) { return nil, errors.New("no namespace") },
	}

	err := steps.doctorGit(t.Context(), "p", model.Runner{Agent: "fake"}).Err
	require.ErrorIs(t, err, readiness.ErrNotChecked)
	require.ErrorContains(t, err, "no namespace")

	steps.enforcer = func(string) (sandbox.Enforcer, error) { return startsPlain{}, nil }
	require.NoError(t, steps.doctorGit(t.Context(), "p", model.Runner{Agent: "fake"}).Err)

	steps.home = func() (string, error) { return "", errors.New("no HOME") }
	err = steps.doctorGit(t.Context(), "p", model.Runner{Agent: "fake"}).Err
	require.ErrorIs(t, err, readiness.ErrNotChecked)
	require.ErrorContains(t, err, "no HOME")
}

func TestReadiness_ACheckWithNoTemporaryFolderIsNotAPass(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "absent"))

	err := inEmptyFolder(func(string) error { return nil })

	require.ErrorIs(t, err, readiness.ErrNotChecked)
}

// The enforcer of a Mac refuses the git of Apple when the engine found no developer folder. The check names the fix and starts nothing.
func TestReadiness_TheGitOfAppleWithNoDeveloperFolderStopsTheStepAndNamesTheFix(t *testing.T) {
	t.Parallel()

	require.FileExists(t, "/usr/bin/git", "the test needs the program that stands for the git of Apple")

	enforcer := &namedEnforcer{name: seatbelt.Name}
	spec := confinedStep(t, enforcer)

	err := gitOf(t.Context(), "/home/me", spec)
	require.ErrorIs(t, err, readiness.ErrSandboxGit)
	require.ErrorContains(t, err, "xcode-select --install")
	assert.Zero(t, enforcer.starts, "the check starts nothing")

	// The git of a Mac runs only with a folder that is there. The git of another system does not read the name.
	spec.Sandbox.Developer = cmp.Or(gitreads.DeveloperFolder(model.EnvPairs(config.ProcessEnv())), "/dev-tools")
	require.NoError(t, gitOf(t.Context(), "/home/me", spec), "with a developer folder the check starts git")
	assert.Positive(t, enforcer.starts)

	spec.Sandbox.Developer, enforcer.name = "", "landlock"
	require.NoError(t, gitOf(t.Context(), "/home/me", spec), "the git in /usr/bin of a system that is no Mac needs no folder")
}

// namedEnforcer starts the command as it is, under the name of a real enforcer, and counts the starts.
type namedEnforcer struct {
	startsPlain
	name   string
	starts int
}

func (e *namedEnforcer) Name() string { return e.name }

func (e *namedEnforcer) Start(ctx context.Context, plan sandbox.Plan, port int, cmd sandbox.Command) (*exec.Cmd, error) {
	e.starts++

	return e.startsPlain.Start(ctx, plan, port, cmd)
}
