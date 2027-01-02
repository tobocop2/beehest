package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/host/skypilot"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
)

// commandsOver gives the engine the commands of p over the gate sandbox box.
func commandsOver(p program.Programs, box gaterun.Sandbox) engineCommands {
	p.Sandbox = sandboxOf(box)

	return engineCommands{run: p}
}

func TestRequestOf_CarriesEveryFieldThatAProgramReadsAndNoBaseBranch(t *testing.T) {
	t.Parallel()

	sandboxed := &model.Sandbox{Network: []string{"example.org"}}
	request := flow.CommandRequest{
		Project: "p", Item: "1", Run: []string{"make", "x"}, Host: "h", Base: "main", PinBase: "pin", BuildHost: "gpu", Timeout: time.Minute, Gate: true,
		MaxNewProcesses: 7, SlotClass: "mutation", SlotCount: 2, WholeHost: true, Place: 4, Stdin: "in", Env: []string{"A=1"}, TreeStart: "abc", Sandbox: sandboxed, EmptyFolder: true, KeepEnd: 9,
	}

	assert.Equal(t, program.Request{
		Project: "p", Item: "1", Run: []string{"make", "x"}, Host: "h", BuildHost: "gpu", Timeout: time.Minute, Gate: true,
		MaxNewProcesses: 7, SlotClass: "mutation", SlotCount: 2, WholeHost: true, Place: 4, Stdin: "in", Env: []string{"A=1"}, TreeStart: "abc", Sandbox: sandboxed, EmptyFolder: true, KeepEnd: 9,
	}, requestOf(request))
}

func TestOutputOf_CarriesTheOutputAndTheExitCode(t *testing.T) {
	t.Parallel()

	assert.Equal(t, flow.CommandOutput{Stdout: "out", Stderr: "err", RC: 3, Printed: "printed"},
		outputOf(program.Output{Stdout: "out", Stderr: "err", RC: 3, Printed: "printed"}))
}

func TestEngineCommands_RunTranslatesTheRequestAndTheOutputAndKeepsTheError(t *testing.T) {
	t.Parallel()

	var spec proc.ExecRunner

	runs := engineCommands{run: program.Programs{
		Trees: treeAt("/tree"),
		Exec: func(s proc.ExecRunner) proc.Runner {
			spec = s

			return scripted{result: model.CommandResult{Stdout: "out", Stderr: "err", ExitCode: 3}, args: new([]string)}
		},
	}}

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"make", "check"}, Env: []string{"A=1"}, Stdin: "in", Timeout: time.Minute})

	require.NoError(t, err)
	assert.Equal(t, flow.CommandOutput{Stdout: "out", Stderr: "err", RC: 3}, got)
	assert.Equal(t, proc.ExecRunner{Binary: "make", Dir: "/tree", Timeout: time.Minute, Only: []string{"A=1"}, Stdin: "in", Job: true}, spec)

	_, err = runs.Run(t.Context(), flow.CommandRequest{})
	require.ErrorIs(t, err, program.ErrEmptyCommand, "the error of the programs reaches the engine as it is")
}

func TestEngineCommands_HostJobsIsNilWithNoHostsAndSubmitsAndAwaitsTheJobOfARequestWithOne(t *testing.T) {
	t.Parallel()

	assert.Nil(t, engineCommands{}.HostJobs(), "a build with no hosts runs a call with a host in one call of Run")

	hosted := &fakeHost{state: model.JobFailed, log: "a.go:3: a mutant lived\n"}
	jobs := engineCommands{run: program.Programs{Hosts: func(string, string) (host.Host, error) { return hosted, nil }}}.HostJobs()
	require.NotNil(t, jobs)

	request := flow.CommandRequest{Project: "p", Item: "1", Host: "h", Run: []string{"echo", "it's"}, SlotClass: "mutation", SlotCount: 2}

	id, err := jobs.Submit(t.Context(), request)
	require.NoError(t, err)
	assert.Equal(t, model.JobID("job-1"), id)
	assert.Equal(t, model.Slot{Class: "mutation", Count: 2}, hosted.spec.Slot, "the slot of the request reaches the job")

	got, err := jobs.Await(t.Context(), request, id)
	require.NoError(t, err)
	assert.Equal(t, flow.CommandOutput{Stdout: "a.go:3: a mutant lived\n", RC: 1}, got)

	failing := engineCommands{run: program.Programs{Hosts: func(string, string) (host.Host, error) { return nil, errFake }}}.HostJobs()

	_, err = failing.Submit(t.Context(), request)
	require.ErrorIs(t, err, errFake)

	_, err = failing.Await(t.Context(), request, id)
	require.ErrorIs(t, err, errFake)
}

func TestSandboxOf_AppliesToAProjectWithTheSandboxOnAndGivesACommandItsOwnNetworkList(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{}
	box := sandboxFor(t, fake, nil)
	given := sandboxOf(box)

	assert.True(t, given.Applies("p", false), "a project with the sandbox on and a local build host runs its gate under the enforcer")
	assert.False(t, sandboxOf(offProject(t, fake)).Applies("p", false), "a project with the sandbox off does not")

	_, code := given.Asked("p", &model.Sandbox{Network: []string{"example.org"}}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	require.Zero(t, code)
	assert.Equal(t, []string{"example.org"}, fake.plan.Domains, "the list of the call replaces gate_network")

	own := t.TempDir()

	_, code = given.Asked("p", &model.Sandbox{}).RunOwn(t.Context(), "p", own, []string{"true"}, nil, 0)
	require.Zero(t, code)
	assert.Contains(t, fake.plan.Write, planned(own), "a folder that beehest made for the command may be written")

	_, code = given.Asked("p", nil).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	require.Zero(t, code)
	assert.Equal(t, []string{"proxy.golang.org"}, fake.plan.Domains, "a gate keeps the list of the project")
}

func TestWiringOf_GivesTheProgramsTheWorktreesTheDiskTheSandboxAndTheHostsOfTheTable(t *testing.T) {
	t.Parallel()

	hosted := &fakeHost{}
	table := newAdapters(nil, nil, nil)
	table.hosts = map[model.HostProvider]hostAdapter{
		skypilot.Name: {build: func(model.Project) (host.Host, error) { return hosted, nil }},
	}

	project := config.Project{Project: model.Project{Name: "h", Host: &model.HostConfig{Provider: skypilot.Name}}}
	cfg := config.Config{Projects: map[string]config.Project{"h": project}}
	trees := worktrees{root: t.TempDir(), repos: t.TempDir(), disk: lowDisk(t)}
	runs := program.New(cfg, wiringOf(cfg, trees, sandboxFor(t, &fakeEnforcer{}, nil), table))

	got, err := runs.Hosts("h", "")
	require.NoError(t, err)

	_, err = got.Submit(t.Context(), model.JobSpec{Name: "j"})
	require.NoError(t, err)
	assert.Equal(t, "j", hosted.spec.Name, "the hosts of the adapter table")

	require.ErrorIs(t, runs.CheckDisk(t.Context(), "p"), host.ErrDiskLow, "the disk floor of the lanes")
	assert.True(t, runs.Sandbox.Applies("p", false), "the sandbox of the gate")

	dir, err := runs.Trees.Path(t.Context(), "h", "1")
	require.NoError(t, err)
	assert.Empty(t, dir, "the worktrees of the engine find no folder for an item that has none")
}

func TestEngineCommands_AGateStepOverProgramsWithNoSandboxWiredRunsAsAPlainProgram(t *testing.T) {
	t.Parallel()

	_, _, programs, ok := e2eBatch(batchForgeFolder(t), config.Config{})
	require.True(t, ok)

	got, err := engineCommands{run: programs}.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"true"}, Gate: true})

	require.NoError(t, err, "the programs of a script build have no sandbox function, and a gate step must not read it")
	assert.Zero(t, got.RC, "stdout %q, stderr %q", got.Stdout, got.Stderr)
}

// batchForgeFolder returns a folder that holds the forge folder and the tree folder of the batch scripts. The programs run in the tree folder, and a
// program whose folder is missing cannot start (exit code 127).
func batchForgeFolder(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, e2eForgeFolder), 0o750))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "tree"), 0o750))

	return dir
}

func TestCloneJobOf_AProjectWithNoRepositoryIsRefusedWithItsName(t *testing.T) {
	t.Parallel()

	_, _, err := cloneJobOf(adapters{}.forge)(t.Context(), nil, model.Project{Name: "p"}, "abc", "true")

	require.ErrorIs(t, err, forge.ErrNoForge)
	assert.ErrorContains(t, err, "find the repository of project p")
}
