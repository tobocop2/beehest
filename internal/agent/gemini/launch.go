package gemini

import "github.com/tobocop2/beehest/internal/agent"

// Plain returns the launch of a run with no sandbox. Each folder of a file of write is opened to the file tools (--include-directories).
// The skills list is not used: the profile has no SkillLine.
func (*Adapter) Plain(_ string, write, _ []string) agent.Launch {
	return agent.Launch{Args: includeDirs(write)}
}

// Sandbox returns the launch of Plain. The profile has no Sandbox, so the runner never asks for a plan.
func (a *Adapter) Sandbox(_ agent.SandboxPlan, runDir string, write, skills []string) agent.Launch {
	return a.Plain(runDir, write, skills)
}

// includeDirs returns --include-directories for the folder of each file of write, once for each folder.
func includeDirs(write []string) []string {
	var args []string

	for _, dir := range agent.FoldersOf(write) {
		args = append(args, "--include-directories", dir)
	}

	return args
}
