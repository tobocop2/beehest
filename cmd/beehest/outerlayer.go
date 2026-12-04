package main

import (
	"fmt"
	"runtime"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

// outerOS is the system on which the sandbox of Claude Code binds folders outside the plan writable while the subprocess scrub is on.
const outerOS = "linux"

// outerLayer returns the outer layer of this system for a CLI whose sandbox needs one, found on path.
func outerLayer(path string) sandbox.Enforcer { //nolint:ireturn // the runner takes each enforcer by the interface
	return outerFor(runtime.GOOS, path)
}

// outerFor returns the outer layer on the system goos: bubblewrap, found on path, on Linux, and none on any other system.
func outerFor(goos, path string) sandbox.Enforcer { //nolint:ireturn // the runner takes each enforcer by the interface
	if goos != outerOS {
		return nil
	}

	return bubblewrap.New(path)
}

// outerOf returns the outer layer for the CLI of a sandboxed step, or the reason why it cannot run here. A step never runs without it on a system that has one.
func (a agents) outerOf(profile agent.Profile) (sandbox.Enforcer, string) { //nolint:ireturn // the runner takes each enforcer by the interface
	if err := a.outer.Check(); err != nil {
		return nil, fmt.Sprintf("%s runs under bubblewrap on this system, so that a sandboxed step writes only the folders of its plan, and the check of bubblewrap failed: %v. "+
			"The step did not start. Install bubblewrap and allow unprivileged user namespaces, or set sandbox = \"off\" in the project to run it with no sandbox", profile.Binary, err)
	}

	return a.outer, ""
}
