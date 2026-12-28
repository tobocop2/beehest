package config

import (
	"fmt"
	"maps"
	"slices"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
)

// hostArg is the host argument of a project: one block that every cluster shares, or a dict that gives each cluster its own block.
type hostArg struct {
	shared   *rawHost
	clusters map[string]*rawHost
}

// hostBlocks is the host block of the default build host, and the block of each cluster when the project gives each cluster its own.
// like is true when the clusters share one block and differ only in its limits.
type hostBlocks struct {
	host     *model.HostConfig
	clusters map[string]*model.HostConfig
	like     bool
}

// Unpack stores one host block, or a dict from cluster name to host block. It refuses any other value.
func (h *hostArg) Unpack(v starlark.Value) error {
	dict, isDict := v.(*starlark.Dict)
	if !isDict {
		one := nested[rawHost]{want: hostSpecName}
		err := one.Unpack(v)
		h.shared = one.block

		return err
	}

	clusters, err := clusterBlocks(dict)
	h.clusters = clusters

	return err
}

// clusterBlocks reads a dict from cluster name to host block.
func clusterBlocks(dict *starlark.Dict) (map[string]*rawHost, error) {
	clusters := map[string]*rawHost{}

	for _, pair := range dict.Items() {
		name, isText := starlark.AsString(pair[0])
		if !isText {
			return clusters, fmt.Errorf("got a key of type %s, want the name of a cluster", pair[0].Type())
		}

		one := nested[rawHost]{want: hostSpecName}
		if err := one.Unpack(pair[1]); err != nil {
			return clusters, fmt.Errorf("cluster %q: %w", name, err)
		}

		clusters[name] = one.block
	}

	return clusters, nil
}

// hostConfigs checks the host argument against build_host and returns the blocks. At least one build host must take gates.
func hostConfigs(buildHost string, project rawProject, registry Adapters) (hostBlocks, error) {
	blocks, err := blocksFor(buildHost, project, registry)
	if err != nil {
		return hostBlocks{}, err
	}

	return blocks, checkGateHosts(project, blocks)
}

// blocksFor checks each host block of the project. A dict gives each cluster its own block; one block is shared.
func blocksFor(buildHost string, project rawProject, registry Adapters) (hostBlocks, error) {
	if project.Host.clusters == nil {
		return sharedHosts(buildHost, project, registry)
	}

	clusters, err := clusterHosts(project, registry)

	return hostBlocks{host: clusters[buildHost], clusters: clusters}, err
}

// clusterHosts checks a dict of host blocks: each key is a build host that build_host lists, and each listed build host other than "local" has a key.
func clusterHosts(project rawProject, registry Adapters) (map[string]*model.HostConfig, error) {
	clusters := map[string]*model.HostConfig{}

	for _, name := range slices.Sorted(maps.Keys(project.Host.clusters)) {
		if err := clusterKey(project, name); err != nil {
			return nil, err
		}

		if raw := project.Host.clusters[name]; raw.Limits != nil {
			return nil, refuseAt(raw.At, "`%s` is for one `host` block that every host shares. Each host of a `host` dict has its own block, so set the keys there.", limitsKeyName)
		}

		block, err := blockFor(name, *project.Host.clusters[name], registry)
		if err != nil {
			return nil, err
		}

		clusters[name] = block
	}

	return clusters, missingCluster(project, clusters)
}

// missingCluster refuses a cluster of build_host other than "local" that has no block in the host dict.
func missingCluster(project rawProject, clusters map[string]*model.HostConfig) error {
	for _, name := range project.BuildHost {
		if name != LocalHost && clusters[name] == nil {
			return refuseAt(project.At, "`build_host` lists `%s`, and the `host` dict has no block for it. Add the entry \"%s\": host(...).", name, name)
		}
	}

	return nil
}

// clusterKey refuses a key of the host dict that build_host does not list.
func clusterKey(project rawProject, name string) error {
	if !slices.Contains(project.BuildHost, name) {
		return refuseAt(project.At, "the `host` dict has a block for `%s`, which `build_host` does not list. Remove the entry, or add `%s` to `build_host`.", name, name)
	}

	return nil
}
