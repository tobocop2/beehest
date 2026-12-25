package main

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox/gaterun"
)

// offProject is a project whose sandbox key is off: only a command call that sets the sandbox keyword runs under the enforcer.
func offProject(t *testing.T, fake *fakeEnforcer) gaterun.Sandbox {
	t.Helper()

	box := sandboxFor(t, fake, nil)
	box.Projects = sandboxedProject(model.SandboxOff, config.LocalHost)

	return box
}

func TestPrograms_ACommandWithTheSandboxKeywordRunsUnderTheEnforcerWhateverTheProjectSays(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{code: 6}
	dir := t.TempDir()
	runs := commandsOver(program.Programs{Trees: treeAt(dir)}, offProject(t, fake))

	got, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"go", "env", "GOCACHE"}, Sandbox: &model.Sandbox{}})

	require.NoError(t, err)
	assert.Equal(t, 6, got.RC)
	assert.Equal(t, []string{"go", "env", "GOCACHE"}, fake.argv)
	assert.Contains(t, got.Stdout, "sandbox fake plan: {")
	assert.False(t, fake.plan.Network, "a sandbox with no list has no network, though the project lists a gate_network")
	assert.Empty(t, fake.plan.Domains)
}

func TestPrograms_ACommandWithTheSandboxKeywordAndNoItemFolderRunsInAnEmptyFolderOfItsOwn(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{}
	runs := commandsOver(program.Programs{Trees: treeAt("")}, offProject(t, fake))

	_, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"true"}, Sandbox: &model.Sandbox{}})

	require.NoError(t, err)
	assert.NotEmpty(t, fake.dir)
	assert.Contains(t, fake.plan.Write, planned(fake.dir), "the empty folder is made for the command alone, so it may write it")
}

func TestPrograms_ACommandWithNoSandboxKeywordRunsOutsideTheEnforcerInAProjectWithTheSandboxOff(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{}
	dir := t.TempDir()

	var spec proc.ExecRunner

	runs := commandsOver(program.Programs{
		Trees: treeAt(dir),
		Exec: func(s proc.ExecRunner) proc.Runner {
			spec = s

			return s
		},
	}, offProject(t, fake))

	_, err := runs.Run(t.Context(), flow.CommandRequest{Project: "p", Item: "1", Run: []string{"true"}, Timeout: time.Minute})

	require.NoError(t, err)
	assert.Nil(t, fake.argv, "the enforcer ran nothing")
	assert.Equal(t, "true", spec.Binary)
}

func TestGateSandbox_AskedGivesACommandItsOwnNetworkListAndLeavesTheListsOfTheProjectAlone(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{}
	box := sandboxFor(t, fake, nil)

	_, code := box.Asked("p", &model.Sandbox{Network: []string{"example.org"}}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	require.Zero(t, code)
	assert.Equal(t, []string{"example.org"}, fake.plan.Domains, "the list of the call replaces gate_network")
	assert.Equal(t, []string{"proxy.golang.org"}, box.Projects["p"].GateNetwork, "the project of the engine keeps its list")
	assert.Equal(t, []string{"cache"}, box.Projects["p"].GateAllowWrite)

	fake = &fakeEnforcer{}
	box = sandboxFor(t, fake, nil)

	_, code = box.Asked("p", nil).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	require.Zero(t, code)
	assert.Equal(t, []string{"proxy.golang.org"}, fake.plan.Domains, "a gate keeps the list of the project")
}

func TestGateSandbox_ACommandGetsNoConfigFileOfTheOwnerAndAGateIsLeftAsItWas(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{}
	box := sandboxFor(t, fake, nil)

	_, code := box.Asked("p", &model.Sandbox{}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, []string{"HOME=/home/me"}, 0)

	require.Zero(t, code)
	assert.Contains(t, fake.env, "GIT_CONFIG_GLOBAL=/dev/null", "the plan closes ~/.gitconfig")
	assert.Contains(t, fake.env, "GIT_CONFIG_NOSYSTEM=1")
	assert.Contains(t, fake.env, "HOME=/home/me", "go and bd keep the home folder that they start from")

	fake = &fakeEnforcer{}
	box = sandboxFor(t, fake, nil)

	_, code = box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, []string{"HOME=/home/me"}, 0)

	require.Zero(t, code)
	assert.NotContains(t, strings.Join(fake.env, "\n"), "GIT_CONFIG", "the gate environment is not changed")
}
