package main

import (
	"errors"
	"fmt"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
)

// errNoSlotClass is the refusal of a command call that names a slot class that the host block of its project does not list.
var errNoSlotClass = errors.New("the host block names no such slot class")

// errClassOff is the refusal of a slot class that has the count 0 on the host.
var errClassOff = errors.New("the host refuses this slot class")

// slotsOf gives the host that a command call with a slot class runs on, and the number of jobs of the class that the host runs at once. A class with the count 0 is refused.
// The host block of the project must list the class. The config load makes every project that declares the host give the same count.
func slotsOf(projects map[string]config.Project) func(project, cluster, class string) (flow.SlotGrant, error) {
	return func(project, cluster, class string) (flow.SlotGrant, error) {
		host, err := slotHost(projects, project, cluster, class)
		if err != nil {
			return flow.SlotGrant{}, err
		}

		count, named := config.SlotCount(projects, host, class)
		if !named {
			// This machine needs no host block, and then runs one job of the class at once.
			count = model.DefaultSlots
		}

		if count == 0 {
			return flow.SlotGrant{}, refusedClass(host, class)
		}

		return flow.SlotGrant{Host: host, Count: count, WholeHost: config.TakesWholeHost(projects, host, class)}, nil
	}
}

// refusedClass is the refusal of a gate or a call whose slot class has the count 0 on the host.
func refusedClass(host, class string) error {
	if class == model.GateClass {
		return fmt.Errorf("%w: the host %s runs no gate: its gate_slots is 0. Remove the host from host_up, or raise gate_slots", errClassOff, host)
	}

	return fmt.Errorf("%w: the host %s runs no job of the class %q: its count in host.slots is 0. Name another host in the call", errClassOff, host, class)
}

// slotHost gives the host of a call and checks that the host block of the project lists the class.
func slotHost(projects map[string]config.Project, project, cluster, class string) (string, error) {
	found, ok := projects[project]
	if !ok {
		return "", fmt.Errorf("%w: %q", errUnknownProject, project)
	}

	on, err := buildsOn(found.Project, cluster)
	if err != nil {
		return "", err
	}

	if class != model.GateClass && class != model.DefaultClass && !listsClass(on.Host, class) {
		return "", fmt.Errorf("%w: the class %q is not in `slots` of the `host` block of project %s, which runs the call on host %s. Add the class to `slots`, or remove `slots` from the call", errNoSlotClass, class, project, on.BuildHost)
	}

	return on.BuildHost, nil
}

// listsClass reports whether the host block names the class in slots.
func listsClass(block *model.HostConfig, class string) bool {
	if block == nil {
		return false
	}

	_, named := block.Slots[class]

	return named
}

// buildsOn is the project as a run on the cluster sees it. This machine counts as a build host with or without a host block.
func buildsOn(project model.Project, cluster string) (model.Project, error) {
	if chosen, err := project.HostFor(cluster); err == nil && chosen == config.LocalHost {
		return project.On(chosen), nil
	}

	return program.OnCluster(project, cluster)
}
