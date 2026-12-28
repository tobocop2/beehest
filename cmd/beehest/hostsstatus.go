package main

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// hostsClient is the client of the status commands. It adds the read of the build hosts, which the flow client does not hold.
type hostsClient struct {
	*flow.Client

	read func(ctx context.Context) ([]host.Reading, error)
}

// Hosts reads each build host that a project declares.
func (c hostsClient) Hosts(ctx context.Context) ([]host.Reading, error) { return c.read(ctx) }

// hostsReader returns the read of the hosts that the projects of cfg declare, over the table of adapters that builds them.
// A host that cannot be built reads as unreadable, so one host never fails the whole status call.
func (a adapters) hostsReader(cfg config.Config) func(ctx context.Context) ([]host.Reading, error) {
	return func(ctx context.Context) ([]host.Reading, error) {
		return host.ReadHosts(ctx, a.declaredHosts(cfg), time.Now, host.ReadTimeout), nil
	}
}

// declaredHosts lists each build host that a project declares, once, in the order of the host names. A project with no host block adds none.
// The first project in name order that declares a host gives its slot counts and its admission keys; the config load refuses projects that disagree on the counts.
func (a adapters) declaredHosts(cfg config.Config) []host.Declared {
	byName := map[string]host.Declared{}

	for _, name := range slices.Sorted(maps.Keys(cfg.Projects)) {
		a.declareClusters(cfg.Projects[name].Project, byName)
	}

	return slices.SortedFunc(maps.Values(byName), func(a, b host.Declared) int { return cmp.Compare(a.Name, b.Name) })
}

// declareClusters adds each cluster of the project with a host block that byName does not hold yet.
func (a adapters) declareClusters(project model.Project, byName map[string]host.Declared) {
	for _, cluster := range project.HostedClusters() {
		if _, seen := byName[cluster]; !seen {
			byName[cluster] = a.declare(project.On(cluster))
		}
	}
}

// admissionOf is the load and the memory pressure over which the host takes no new job.
func admissionOf(block *model.HostConfig) host.Admission {
	return host.Admission{MaxPressure: block.MaxMemoryPressure, TargetLoad: block.TargetLoad}
}

// declare describes the build host of the project, which carries the block of its cluster. A host that cannot be built keeps the reason in BuildErr.
func (a adapters) declare(project model.Project) host.Declared {
	declared := host.Declared{
		Name: project.BuildHost, Provider: project.Host.Provider, Caps: config.SlotCaps(project.Host),
		Limits: admissionOf(project.Host), FloorGB: project.Host.DiskFloorGB, Cleanup: project.Host.CleanupCommand != "",
	}

	built, err := a.buildHost(project)
	if err != nil {
		declared.BuildErr = err

		return declared
	}

	// Only a provider that reads its load implements host.Reader; the others show n/a.
	if reader, ok := built.(host.Reader); ok {
		declared.Reader = reader
	}

	return declared
}
