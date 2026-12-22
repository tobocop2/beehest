package codex

import "github.com/tobocop2/beehest/internal/agent"

// Plain returns the launch of a run with no sandbox. Each folder of a file of in.Write is added as a writable root (--add-dir).
// The skills list is not used: the profile has no SkillLine.
func (Adapter) Plain(in agent.LaunchInput) agent.Launch {
	return agent.Launch{Args: addDirs(in.Write)}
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
