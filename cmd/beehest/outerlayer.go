package main

import (
	"fmt"
	"runtime"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

const (
	// outerOS is the system on which the sandbox of Claude Code binds folders outside the plan writable while the subprocess scrub is on.
	outerOS = "linux"
	// seatbeltOS is the system on which the usage read runs under Seatbelt.
	seatbeltOS = "darwin"
)

// outerFor returns the layer that confines the usage read on the system goos: bubblewrap, found on path, on Linux, Seatbelt on macOS, and none on any other system.
func outerFor(goos, path string) sandbox.Enforcer { //nolint:ireturn // the runner takes each enforcer by the interface
	switch goos {
	case outerOS:
		return bubblewrap.New(path)
	case seatbeltOS:
		return seatbelt.New()
	}

	return nil
}

// stepOuterLayer returns the outer layer of a sandboxed step on this system.
func stepOuterLayer(path string) sandbox.Enforcer { //nolint:ireturn // the runner takes each enforcer by the interface
	return stepOuterFor(runtime.GOOS, path)
}

// stepOuterFor returns the outer layer of a sandboxed step on the system goos: bubblewrap on Linux, and none elsewhere. The sandbox of the CLI on macOS keeps the writes
// in the plan and needs the network of the step, which a Seatbelt plan of the outer layer would close.
func stepOuterFor(goos, path string) sandbox.Enforcer { //nolint:ireturn // the runner takes each enforcer by the interface
	if goos != outerOS {
		return nil
	}

	return outerFor(goos, path)
}

// usageLayer returns the layer that confines the usage read of this system, with the PATH to find its program on.
func usageLayer(path string) sandbox.Enforcer { //nolint:ireturn // the runner takes each enforcer by the interface
	return outerFor(runtime.GOOS, path)
}

// outerOf returns the outer layer for the CLI of a sandboxed step, or the reason why it cannot run here. A step never runs without it on a system that has one.
func (a agents) outerOf(profile agent.Profile) (sandbox.Enforcer, string) { //nolint:ireturn // the runner takes each enforcer by the interface
	if err := a.outer.Check(); err != nil {
		return nil, fmt.Sprintf("%s runs under bubblewrap on this system, so that a sandboxed step writes only the folders of its plan, and the check of bubblewrap failed: %v. "+
			"The step did not start. Install bubblewrap and allow unprivileged user namespaces, or set sandbox = \"off\" in the project to run it with no sandbox", profile.Binary, err)
	}

	return a.outer, ""
}
