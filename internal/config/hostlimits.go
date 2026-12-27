package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
)

// limitsKeyName is the key that gives a host of a list its own limits.
const limitsKeyName = "host.limits"

// hostLimits is the limits argument of the host block: a dict from a host of build_host to the limits that differ from the shared block, as key and value pairs.
type hostLimits map[string][]starlark.Tuple

// limitSpec is the schema of the limits of one host.
func limitSpec() spec {
	return spec{limitsKeyName, []string{"gate_slots?", "slots?", "target_load?", "max_memory_pressure?", "slot_memory?"}}
}

// Unpack stores a dict from host names to dicts of limits. It refuses any other value and a key that is no limit.
func (l *hostLimits) Unpack(v starlark.Value) error {
	dict, ok := v.(*starlark.Dict)
	if !ok {
		return fmt.Errorf("`%s`: got %s, want a dict of host names to limits", limitsKeyName, v.Type())
	}

	*l = hostLimits{}

	for _, item := range dict.Items() {
		name, limits, err := limitsEntry(item)
		if err != nil {
			return err
		}

		(*l)[name] = limits
	}

	return nil
}

// limitsEntry reads one entry of the dict: a host name and its limits.
func limitsEntry(item starlark.Tuple) (string, []starlark.Tuple, error) {
	name, isText := starlark.AsString(item[0])
	limits, isDict := item[1].(*starlark.Dict)

	if !isText || !isDict {
		return "", nil, fmt.Errorf("`%s` holds %s: %s, want a host name and a dict of limits", limitsKeyName, item[0].String(), item[1].String())
	}

	for _, key := range limits.Keys() {
		if text, _ := starlark.AsString(key); !slices.Contains(limitSpec().arguments(), text) {
			return "", nil, fmt.Errorf("`%s` of %q has the key %s, which is no limit. Use %s", limitsKeyName, name, key.String(), strings.Join(limitSpec().arguments(), ", "))
		}
	}

	return name, limits.Items(), nil
}

// limited returns the block with the limits in place of its own values.
func (r rawHost) limited(limits []starlark.Tuple) (rawHost, error) {
	err := limitSpec().unpack(r.At, limits, &r.GateSlots, &r.Slots, &r.TargetLoad, &r.MaxMemoryPressure, &r.SlotMemory)

	return r, err
}

// sharedHosts checks the one block that every host shares and returns it, with a block for each host when the block has limits.
func sharedHosts(buildHost string, project rawProject, registry Adapters) (hostBlocks, error) {
	shared, err := hostConfig(buildHost, project, registry)
	if err != nil || shared == nil || project.Host.shared.Limits == nil {
		return hostBlocks{host: shared}, err
	}

	if err = checkLimitNames(project); err != nil {
		return hostBlocks{}, err
	}

	clusters := make(map[string]*model.HostConfig, len(project.BuildHost))

	for _, name := range project.BuildHost {
		if clusters[name], err = limitedHost(name, *project.Host.shared, registry); err != nil {
			return hostBlocks{}, err
		}
	}

	return hostBlocks{host: clusters[buildHost], clusters: clusters, like: true}, nil
}

// checkLimitNames refuses limits beside one build host, and limits for a name that build_host does not list.
func checkLimitNames(project rawProject) error {
	at := project.Host.shared.At

	if len(project.BuildHost) <= 1 {
		return refuseAt(at, "`%s` is for a `build_host` that lists more than one host. Set the keys in the `host` block itself.", limitsKeyName)
	}

	for _, name := range slices.Sorted(maps.Keys(project.Host.shared.Limits)) {
		if !slices.Contains(project.BuildHost, name) {
			return refuseAt(at, "`%s` names the host %q, which `build_host` does not list. Remove the entry, or add the host to `build_host`.", limitsKeyName, name)
		}
	}

	return nil
}

// limitedHost checks the shared block with the limits of one host in it.
func limitedHost(name string, shared rawHost, registry Adapters) (*model.HostConfig, error) {
	raw, err := shared.limited(shared.Limits[name])
	if err != nil {
		return nil, fmt.Errorf("%w The limits are those of the host %q", err, name)
	}

	block, err := buildHostConfig(raw, registry)
	if err != nil {
		return nil, fmt.Errorf("%w The limits are those of the host %q", err, name)
	}

	return block, nil
}

// checkGateHosts refuses a project whose every build host has no gate slot.
func checkGateHosts(project rawProject, blocks hostBlocks) error {
	hosts := model.Project{Host: blocks.host, ClusterHosts: blocks.clusters}

	if slices.ContainsFunc(project.BuildHost, hosts.TakesGates) {
		return nil
	}

	return refuseAt(project.At, "each host of build_host has gate_slots = 0, so no gate can run. Raise it on one host.")
}
