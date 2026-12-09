package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
)

var errNoSuchHost = errors.New("no such host")

// readerHost is a build host that reports its load. It keeps the time that the read has left, when left is set.
type readerHost struct {
	host.Host

	load model.HostLoad
	left *atomic.Int64
}

func (r readerHost) ReadHost(ctx context.Context) (model.HostStatus, model.HostLoad, error) {
	if deadline, ok := ctx.Deadline(); ok && r.left != nil {
		r.left.Store(int64(time.Until(deadline)))
	}

	return model.HostStatus{State: model.HostUp}, r.load, nil
}

func statusProject(name string, provider model.HostProvider, hosts ...string) config.Project {
	return config.Project{Project: model.Project{
		Name: name, BuildHost: hosts[0], BuildHosts: hosts,
		Host: &model.HostConfig{Provider: provider, GateSlots: 1, Slots: map[string]int{"default": 3}},
	}}
}

// statusTable builds a reader host for the ssh provider and a plain host for any other.
func statusTable(load model.HostLoad) adapters { return statusTableTimed(load, nil) }

// statusTableTimed is statusTable with readers that keep the time that their read has left in left.
func statusTableTimed(load model.HostLoad, left *atomic.Int64) adapters {
	build := func(project model.Project) (host.Host, error) {
		if project.BuildHost == "missing" {
			return nil, errNoSuchHost
		}

		if project.Host.Provider == ssh.Name {
			return readerHost{load: load, left: left}, nil
		}

		return plainHost{}, nil
	}

	return adapters{hosts: map[model.HostProvider]hostAdapter{ssh.Name: {build: build}, "slurm": {build: build}}}
}

func TestDeclaredHosts_ListsEachHostOnceInNameOrderWithTheKeysOfTheFirstProject(t *testing.T) {
	t.Parallel()

	first := statusProject("a", ssh.Name, "zeta", "alpha")
	first.Host.MaxMemoryPressure, first.Host.TargetLoad = 60, 0.8

	second := statusProject("b", ssh.Name, "alpha")
	second.Host.TargetLoad = 0.2

	local := config.Project{Project: model.Project{Name: "c", BuildHost: "laptop"}}

	got := statusTable(model.HostLoad{}).declaredHosts(config.Config{Projects: map[string]config.Project{"b": second, "a": first, "c": local}})

	require.Len(t, got, 2, "a host that two projects declare is listed once, and a project with no host block adds none")
	assert.Equal(t, "alpha", got[0].Name)
	assert.Equal(t, "zeta", got[1].Name)
	assert.Equal(t, host.Admission{MaxPressure: 60, TargetLoad: 0.8}, got[0].Limits, "the first project in name order gives the keys")
	assert.Equal(t, map[string]int{"default": 3, "gate": 1}, got[0].Caps)
	assert.Equal(t, model.HostProvider("ssh"), got[0].Provider)
	assert.NotNil(t, got[0].Reader)
}

func TestDeclaredHosts_AProviderWithNoReadingHasNoReader(t *testing.T) {
	t.Parallel()

	got := statusTable(model.HostLoad{}).declaredHosts(config.Config{Projects: map[string]config.Project{"a": statusProject("a", "slurm", "cluster")}})

	require.Len(t, got, 1)
	assert.Nil(t, got[0].Reader)
	assert.Equal(t, model.HostProvider("slurm"), got[0].Provider)
}

func TestDeclaredHosts_AHostThatCannotBeBuiltKeepsTheReason(t *testing.T) {
	t.Parallel()

	got := statusTable(model.HostLoad{}).declaredHosts(config.Config{Projects: map[string]config.Project{"a": statusProject("a", ssh.Name, "missing")}})

	require.Len(t, got, 1)
	require.ErrorIs(t, got[0].BuildErr, errNoSuchHost)
	assert.Nil(t, got[0].Reader)
	assert.Equal(t, map[string]int{"default": 3, "gate": 1}, got[0].Caps)
}

func TestHostsClient_GivesTheReadOfAHostTheReadTimeout(t *testing.T) {
	t.Parallel()

	var left atomic.Int64

	cfg := config.Config{Projects: map[string]config.Project{"a": statusProject("a", ssh.Name, "acc1209")}}
	client := hostsClient{read: statusTableTimed(model.HostLoad{}, &left).hostsReader(cfg)}

	_, err := client.Hosts(t.Context())
	require.NoError(t, err)

	got := time.Duration(left.Load())
	assert.LessOrEqual(t, got, host.ReadTimeout, "the status call ends a dead host at the read timeout, not later")
	assert.Greater(t, got, host.ReadTimeout-5*time.Second, "the read gets the whole timeout, and the timeout is set")
}

func TestHostsClient_ReadsTheDeclaredHostsThroughTheTable(t *testing.T) {
	t.Parallel()

	load := model.HostLoad{One: 0.1, Cores: 4, Disk: model.DiskReading{FreeBytes: 1 << 30, Readable: true}}
	cfg := config.Config{Projects: map[string]config.Project{"a": statusProject("a", ssh.Name, "acc1209")}}

	client := hostsClient{read: statusTable(load).hostsReader(cfg)}

	got, err := client.Hosts(t.Context())
	require.NoError(t, err)

	require.Len(t, got, 1)
	assert.Equal(t, "acc1209", got[0].Name)
	assert.Equal(t, host.VerdictIdle, got[0].Verdict)
	assert.Equal(t, uint64(1<<30), got[0].DiskFreeBytes)

}

func TestHostsClient_AHostThatCannotBeBuiltIsUnreadableAndDoesNotFailTheCall(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Projects: map[string]config.Project{"a": statusProject("a", ssh.Name, "missing", "acc1209")}}
	client := hostsClient{read: statusTable(model.HostLoad{Cores: 4}).hostsReader(cfg)}

	got, err := client.Hosts(t.Context())
	require.NoError(t, err, "one host that cannot be built never fails the status call")

	require.Len(t, got, 2)
	assert.Equal(t, "acc1209", got[0].Name)
	assert.Equal(t, host.VerdictIdle, got[0].Verdict, "the other host is still read")
	assert.Equal(t, "missing", got[1].Name)
	assert.Equal(t, host.VerdictUnreadable, got[1].Verdict)
	assert.Equal(t, "the host cannot be built: no such host", got[1].Error)
}
