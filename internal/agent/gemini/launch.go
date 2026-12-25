package gemini

import (
	"maps"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/agent"
)

// Plain returns the launch of a run with no sandbox. Each folder of a file of in.Write is opened to the file tools (--include-directories).
// The plan mode of a run that may not edit writes no file there, so the answer of such a run carries the outputs.
// A run that may start no subagent gets the settings of subagentsOff. The skills list is not used: the profile has no SkillLine.
func (a *Adapter) Plain(in agent.LaunchInput) agent.Launch {
	var launch agent.Launch

	if !in.Subagents {
		launch = subagentsOff(a.settings, in.RunDir)
	}

	launch.Args = includeDirs(in.Write)

	return launch.WithAnswer(in)
}

// Sandbox returns the launch of Plain with the sandbox of Gemini off and its temporary files in the temporary folder of the plan.
func (a *Adapter) Sandbox(plan agent.SandboxPlan, in agent.LaunchInput) agent.Launch {
	box := a.Plain(in)
	env := map[string]string{"GEMINI_SANDBOX": "false", "TMPDIR": plan.Temp, "TMPPREFIX": filepath.Join(plan.Temp, "zsh")}
	maps.Copy(env, box.Env)
	box.Env = env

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
