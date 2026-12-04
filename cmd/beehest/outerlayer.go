package main

import (
	"fmt"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// outerOf returns the outer layer for the CLI of a sandboxed step, or the reason why it cannot run here. A step never runs without it on the system that the profile names.
func (a agents) outerOf(profile agent.Profile) (sandbox.Enforcer, string) { //nolint:ireturn // the runner takes each enforcer by the interface
	if err := a.outer.Check(); err != nil {
		return nil, fmt.Sprintf("%s runs under bubblewrap on this system, so that a sandboxed step writes only the folders of its plan, and the check of bubblewrap failed: %v. "+
			"The step did not start. Install bubblewrap and allow unprivileged user namespaces, or set sandbox = \"off\" in the project to run it with no sandbox", profile.Binary, err)
	}

	return a.outer, ""
}
