package gemini

import "github.com/tobocop2/beehest/internal/agent"

// Plain returns the launch of a run with no sandbox. Each folder of a file of write is opened to the file tools (--include-directories).
// The skills list is not used: the profile has no SkillLine.
func (*Adapter) Plain(_ string, write, _ []string) agent.Launch {
	return agent.Launch{Args: includeDirs(write)}
}

// Sandbox returns the launch of Plain with the sandbox of Gemini off and its temporary files in the temporary folder of the plan.
func (a *Adapter) Sandbox(plan agent.SandboxPlan, runDir string, write, skills []string) agent.Launch {
	box := a.Plain(runDir, write, skills)
	box.Env = map[string]string{"GEMINI_SANDBOX": "false", "TMPDIR": plan.Temp}

	return box
}

// includeDirs returns --include-directories for the folder of each file of write, once for each folder.
func includeDirs(write []string) []string {
	var args []string

	for _, dir := range agent.FoldersOf(write) {
		args = append(args, "--include-directories", dir)
	}

	return args
}
