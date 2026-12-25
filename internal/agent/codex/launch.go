package codex

import (
	"slices"

	"github.com/tobocop2/beehest/internal/agent"
)

// Plain returns the launch of a run with no sandbox. Each folder of a file of in.Write is added as a writable root (--add-dir).
// The read-only sandbox of a run that may not edit ignores that root, so the answer of such a run carries the outputs. The launch adds nothing for
// a skill of in.Skills: Codex loads every skill of the skills folder of CODEX_HOME itself, and that is the folder where the engine finds the declared ones.
func (Adapter) Plain(in agent.LaunchInput) agent.Launch {
	return agent.Launch{Args: slices.Concat(subagentsOff(in), addDirs(in.Write))}.WithAnswer(in)
}

// subagentsOff returns the overrides that turn both subagent features off, or none for a run that may start subagents. An override wins over the config.toml
// of the login folder, where features.multi_agent_v2 alone would keep the subagents on.
func subagentsOff(in agent.LaunchInput) []string {
	if in.Subagents {
		return nil
	}

	return []string{"-c", "agents.enabled=false", "-c", "features.multi_agent_v2=false"}
}

// addDirs returns --add-dir for the folder of each file of write, once for each folder, so the sandbox lets the shell write there.
func addDirs(write []string) []string {
	var args []string

	for _, dir := range agent.FoldersOf(write) {
		args = append(args, "--add-dir", dir)
	}

	return args
}

// Sandbox returns the launch of Plain. The profile has no Sandbox, so the runner never asks for a plan.
func (a Adapter) Sandbox(_ agent.SandboxPlan, in agent.LaunchInput) agent.Launch {
	return a.Plain(in)
}
