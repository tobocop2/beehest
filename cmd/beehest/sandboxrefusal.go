package main

import (
	"cmp"
	"os"
	"runtime"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
	"github.com/tobocop2/beehest/internal/sandbox/gitreads"
)

// runnerSandbox returns the check that the dry run of a workflow makes of the sandbox of each runner. It asks the same code that a step asks when it starts.
func runnerSandbox(table adapters, env map[string]string) cli.RunnerSandbox {
	return agents{adapter: table.agent, home: os.UserHomeDir, enforcer: gitreads.ChooseEnforcer, outer: bubblewrap.New(env["PATH"]), goos: runtime.GOOS}.sandboxRefusalOf
}

// sandboxRefusalOf says why a step of the project does not start on the runner for its sandbox, or returns "". boxed says whether the step has a sandbox.
// It returns "" for a runner whose agent has no adapter.
func (a agents) sandboxRefusalOf(project config.Project, runner model.Runner, boxed bool) string {
	adapter := a.adapter(runner.Agent)
	if adapter == nil {
		return ""
	}

	a.projects = map[string]config.Project{project.Name: project}

	var box *agent.SandboxPlan
	if boxed {
		box = &agent.SandboxPlan{}
	}

	folder, unknown := a.configFolder(runner, adapter)
	enforcer, unconfined := a.enforcerOf(project.Name, adapter, box)
	spec := agent.Spec{Adapter: adapter, Runner: runner, Sandbox: box, Enforcer: enforcer}

	return cmp.Or(unknown, confinedFolderNote(boxed, runner, adapter, folder), unconfined, agent.SandboxRefusal(spec, adapter.Profile(), a.goos))
}
