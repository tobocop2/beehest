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
)

// hostsClient is the client of the status commands. It adds the read of the build hosts, which the flow client does not hold.
type hostsClient struct {
	*flow.Client

	read func(ctx context.Context) ([]host.HostReading, error)
}

// Hosts reads each build host that a project declares.
func (c hostsClient) Hosts(ctx context.Context) ([]host.HostReading, error) { return c.read(ctx) }

// hostsReader returns the read of the hosts that the projects of cfg declare, over the table of adapters that builds them.
func (a adapters) hostsReader(cfg config.Config) func(ctx context.Context) ([]host.HostReading, error) {
	return func(ctx context.Context) ([]host.HostReading, error) {
		declared, err := a.declaredHosts(cfg)
		if err != nil {
			return nil, err
		}

		return host.ReadHosts(ctx, declared, time.Now, host.ReadTimeout), nil
	}
}

// declaredHosts lists each build host that a project declares, once, in the order of the host names. A project with no host block adds none.
// The first project in name order that declares a host gives its slot counts and its admission keys; the config load refuses projects that disagree on the counts.
func (a adapters) declaredHosts(cfg config.Config) ([]host.Declared, error) {
	byName := map[string]host.Declared{}

	for _, name := range slices.Sorted(maps.Keys(cfg.Projects)) {
		project := cfg.Projects[name].Project
		if project.Host == nil {
			continue
		}

		for _, cluster := range project.DeclaredHosts() {
			if _, seen := byName[cluster]; seen {
				continue
			}

			project.BuildHost = cluster

			built, err := a.buildHost(project)
			if err != nil {
				return nil, err
			}

			// Only a provider that reads its load implements host.Reader; the others show n/a.
			reader, _ := built.(host.Reader)

			byName[cluster] = host.Declared{
				Name: cluster, Provider: project.Host.Provider, Reader: reader, Caps: config.SlotCaps(project.Host),
				Limits: host.Admission{MaxPressure: project.Host.MaxMemoryPressure, TargetLoad: project.Host.TargetLoad},
			}
		}
	}

	return slices.SortedFunc(maps.Values(byName), func(a, b host.Declared) int { return cmp.Compare(a.Name, b.Name) }), nil
}
