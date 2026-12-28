package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
)

// These tests load the config files of two users and read their hosts through the host keeper of the engine.

// usersHosts loads the project p with the host keys in hosts. Each host answers with its load in loads.
func usersHosts(t *testing.T, hosts string, loads map[string]model.HostLoad) (config.Project, hostStop, map[string]host.Declared) {
	t.Helper()

	project, problems := loadHostProject(t, `repo = "o/n", forge = "github", base_branch = "main", gate = "make check", test_report = "r.xml", `+hosts)
	require.Empty(t, problems)

	build := func(built model.Project) (host.Host, error) { return readerHost{load: loads[built.BuildHost]}, nil }
	table := adapters{hosts: map[model.HostProvider]hostAdapter{ssh.Name: {build: build}}}
	projects := map[string]config.Project{"p": project}

	stop := hostStop{block: blocksOf(projects), programs: program.Programs{
		Declared: func(_, cluster string) (string, error) { return project.HostFor(cluster) },
		Hosts:    func(_, cluster string) (host.Host, error) { return build(project.On(cluster)) },
	}}

	declared := map[string]host.Declared{}
	for _, one := range table.declaredHosts(config.Config{Projects: projects}) {
		declared[one.Name] = one
	}

	return project, stop, declared
}

func TestHosts_TheTeamWithThreeBuildServers(t *testing.T) {
	t.Parallel()

	project, stop, declared := usersHosts(t, `build_host = ["big-1", "big-2", "small"], host = host(
    provider = "ssh", disk_floor_gb = 50, disk_wait_minutes = 30, cleanup_command = "docker builder prune --force --filter until=24h",
    gate_slots = 3, slots = {"mutation": 2}, target_load = 1.0,
    limits = {"small": {"gate_slots": 1, "slots": {"mutation": 0}}},
)`, map[string]model.HostLoad{"big-1": {One: 40, Cores: 32}, "big-2": {One: 1.6, Cores: 32}, "small": {One: 2, Cores: 8}})

	require.Equal(t, []string{"big-1", "big-2", "small"}, project.PlacedHosts(), "every server takes gates")

	read := stop.Candidates(context.Background(), "p", project.PlacedHosts())
	require.Len(t, read, 3)

	for i, wantOver := range []bool{true, false, false} {
		assert.True(t, read[i].Ready, read[i].Name)
		assert.Equal(t, wantOver, read[i].Over, "only big-1 is over the target load: %s", read[i].Name)
	}

	assert.Less(t, read[1].Load, read[2].Load)
	assert.Equal(t, map[string]int{"gate": 3, "mutation": 2, "default": 1}, declared["big-2"].Caps)
	assert.Equal(t, map[string]int{"gate": 1, "mutation": 0, "default": 1}, declared["small"].Caps)

	for _, name := range project.PlacedHosts() {
		assert.Equal(t, "docker builder prune --force --filter until=24h", project.HostOf(name).CleanupCommand)
		assert.Equal(t, 50, declared[name].FloorGB)
		assert.True(t, declared[name].Cleanup, name)
	}

	grant := slotsOf(map[string]config.Project{"p": project})

	_, err := grant("p", "small", "mutation")
	require.ErrorIs(t, err, errClassOff)

	got, err := grant("p", "small", model.GateClass)
	require.NoError(t, err)
	assert.Equal(t, flow.SlotGrant{Host: "small", Count: 1}, got)
}

func TestHosts_ThePersonWithALaptopAndAMiniPC(t *testing.T) {
	t.Parallel()

	project, _, declared := usersHosts(t, `build_host = "mini", host = host(
    provider = "ssh", disk_floor_gb = 20, disk_wait_minutes = 60, cleanup_command = "go clean -cache",
    gate_slots = 2, slots = {"bench": "all"},
)`, nil)

	assert.Equal(t, "mini", project.GateHost())
	assert.Empty(t, project.PlacedHosts(), "one host is no choice")
	assert.Equal(t, "go clean -cache", project.Host.CleanupCommand)
	assert.Equal(t, map[string]int{"gate": 2, "bench": 1, "default": 1}, declared["mini"].Caps)

	got, err := slotsOf(map[string]config.Project{"p": project})("p", "", "bench")
	require.NoError(t, err)
	assert.Equal(t, flow.SlotGrant{Host: "mini", Count: 1, WholeHost: true}, got)
}
