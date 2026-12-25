package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// buildsHere is a project that builds on this machine, with the host block, or with none when it is nil.
func buildsHere(name string, block *model.HostConfig) config.Project {
	return config.Project{Project: model.Project{Name: name, BuildHost: config.LocalHost, Host: block}}
}

func TestSlotsOf_AProjectThatBuildsHereGetsTheCountsOfItsBlockAndOneWithNoBlock(t *testing.T) {
	t.Parallel()

	blocked := slotsOf(map[string]config.Project{"p": buildsHere("p", &model.HostConfig{Local: true, GateSlots: 2, Slots: map[string]int{"mutation": 3}})})
	bare := slotsOf(map[string]config.Project{"p": buildsHere("p", nil)})

	tests := []struct {
		name  string
		grant func(project, cluster, class string) (flow.SlotGrant, error)
		class string
		want  int
	}{
		{"a class of the block", blocked, "mutation", 3},
		{"the gates of the block", blocked, model.GateClass, 2},
		{"the default class of the block", blocked, model.DefaultClass, 1},
		{"the default class with no block", bare, model.DefaultClass, 1},
		{"the gates with no block", bare, model.GateClass, 1},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, err := test.grant("p", "", test.class)

			require.NoError(t, err)
			assert.Equal(t, flow.SlotGrant{Host: config.LocalHost, Count: test.want}, got)
		})
	}

	_, err := bare("p", "", "mutation")
	require.ErrorIs(t, err, errNoSlotClass, "a class needs a host block that lists it")

	_, err = bare("p", "box", model.DefaultClass)
	require.ErrorIs(t, err, errNoHost)
}

func TestBuildHost_NoAdapterServesTheBlockOfThisMachine(t *testing.T) {
	t.Parallel()

	_, err := newAdapters(nil, nil, nil).buildHost(buildsHere("p", &model.HostConfig{Local: true}).Project)

	require.ErrorContains(t, err, "project p: no host block of a cluster")
}

func TestLocalDisk_TheBlockOfThisMachineGivesTheFloorBeforeTheBlockOfACluster(t *testing.T) {
	t.Parallel()

	project := model.Project{
		Name: "p", BuildHost: "box", BuildHosts: []string{"box", config.LocalHost}, Host: &model.HostConfig{DiskFloorGB: 500},
		ClusterHosts: map[string]*model.HostConfig{"box": {DiskFloorGB: 500}, config.LocalHost: {Local: true, DiskFloorGB: 10}},
	}

	disk := diskWith(t, 20, 20)
	disk.projects = map[string]config.Project{"p": {Project: project}}
	require.NoError(t, disk.check(t.Context(), "p"), "20 GB is above the floor of this machine")

	disk = diskWith(t, 5, 5)
	disk.projects = map[string]config.Project{"p": {Project: project}}
	require.ErrorIs(t, disk.check(t.Context(), "p"), host.ErrDiskLow)
}

func TestProjectGate_TheGateOnThisMachineRunsForMaxRunOfItsBlock(t *testing.T) {
	t.Parallel()

	var limits []time.Duration

	local := func(_, _, _ string, timeout time.Duration) proc.Runner {
		limits = append(limits, timeout)

		return recording{run: func([]string) model.CommandResult { return model.CommandResult{} }}
	}
	gate := projectGate{
		programs: program.Programs{Local: local},
		projects: map[string]config.Project{"p": buildsHere("p", &model.HostConfig{Local: true, MaxRun: 3 * time.Hour}), "bare": buildsHere("bare", nil)},
	}

	for _, project := range []string{"p", "bare"} {
		gate.shellFor(project)(t.Context(), t.TempDir(), "true")
		gate.programShellFor(project)(t.Context(), t.TempDir(), t.TempDir(), "true")
	}

	assert.Equal(t, []time.Duration{3 * time.Hour, 3 * time.Hour, time.Hour, time.Hour}, limits)
}

func TestSandboxOf_AHostJobOnThisMachineKeepsTheNetworkListOfTheProject(t *testing.T) {
	t.Parallel()

	fake := &fakeEnforcer{}
	job := sandboxOf(sandboxFor(t, fake, nil)).Job("p")

	_, code := job.Run(t.Context(), "p", t.TempDir(), []string{"true"}, []string{"PATH=/bin"}, 0)
	require.Zero(t, code)
	assert.Equal(t, []string{"proxy.golang.org"}, fake.plan.Domains)

	own := t.TempDir()

	_, code = job.RunOwn(t.Context(), "p", own, []string{"true"}, []string{"PATH=/bin"}, 0)
	require.Zero(t, code)
	assert.Contains(t, fake.plan.Write, planned(own))
}

func TestWiringOf_AHostJobOnThisMachineSeesNoSecretOfTheEngine(t *testing.T) {
	t.Setenv("GH_TOKEN", "a-secret-of-the-owner")

	cfg := config.Config{Projects: map[string]config.Project{"p": buildsHere("p", nil)}}

	tests := map[string]struct{ gate, sandboxed bool }{
		"a command with no sandbox": {false, false},
		"a command in the sandbox":  {false, true},
		"a gate with no sandbox":    {true, false},
		"a gate in the sandbox":     {true, true},
	}

	for name, test := range tests { //nolint:paralleltest // t.Setenv changes the environment of the process
		t.Run(name, func(t *testing.T) {
			fake := &fakeEnforcer{}
			wiring := wiringOf(cfg, worktrees{root: t.TempDir(), repos: t.TempDir()}, sandboxFor(t, fake, nil), newAdapters(nil, nil, nil))

			if !test.sandboxed {
				wiring.Sandbox = program.Sandbox{}
			}

			out, err := program.New(cfg, wiring).Run(context.Background(), program.Request{Project: "p", Item: "1", Run: []string{"env"}, Host: "build", EmptyFolder: true, Gate: test.gate})
			require.NoError(t, err)

			seen := out.Stdout
			if test.sandboxed {
				seen = strings.Join(fake.env, "\n")
			}

			assert.Contains(t, seen, "PATH=")
			assert.NotContains(t, seen, "GH_TOKEN")
			assert.NotContains(t, seen, "a-secret-of-the-owner")
		})
	}
}
