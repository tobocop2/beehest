package gemini

import (
	"maps"
	"path/filepath"
	"slices"

	"github.com/tobocop2/beehest/internal/agent"
)

// skillsFolder is the folder of settingsFolder that Gemini loads the skills of the user from.
const skillsFolder = "skills"

// runPolicy is the policy file of a run in its run folder, and skillRule its text: the plan mode refuses the tool that loads a skill unless a policy allows it.
const (
	runPolicy = "gemini-policy.toml"
	skillRule = "[[rule]]\ntoolName = \"activate_skill\"\ndecision = \"allow\"\npriority = 100\nmodes = [\"plan\"]\n"
)

// Plain returns the launch of a run with no sandbox. Each folder of a file of in.Write is opened to the file tools (--include-directories).
// The plan mode of a run that may not edit writes no file there, so the answer of such a run carries the outputs.
// A run that may start no subagent gets the settings of subagentsOff. Gemini loads each skill of in.Skills itself, from the config folder of the runner, and
// a run that may not edit gets the policy that lets it load one.
func (a *Adapter) Plain(in agent.LaunchInput) agent.Launch {
	return a.launch(in, agent.FoldersOf(in.Write))
}

// Sandbox returns the launch of Plain with the sandbox of Gemini off and its temporary files in the temporary folder of the plan.
// GEMINI_CLI_HOME names the login folder of the run, also for a runner with no config folder, and a copy of each skill of in.Skills lies there, because the
// skills folder of the runner is closed to the run. The Go module cache of the plan is open to the file tools and to the go command of the shell. The
// enforcer keeps it read only.
func (a *Adapter) Sandbox(plan agent.SandboxPlan, in agent.LaunchInput) agent.Launch {
	folders := agent.FoldersOf(in.Write)
	if plan.ModuleCache != "" {
		folders = append(folders, plan.ModuleCache)
	}

	box := a.launch(in, folders)
	env := map[string]string{homeVar: plan.LoginFolder(), "GEMINI_SANDBOX": "false", "TMPDIR": plan.Temp, "TMPPREFIX": filepath.Join(plan.Temp, "zsh")}
	maps.Copy(env, plan.ConfinedGoEnv())
	maps.Copy(env, box.Env)
	box.Env, box.LoginCopies = env, skillCopies(in.Skills)

	return box
}

// launch returns the launch of a run whose file tools may use folders beside the work folder.
func (a *Adapter) launch(in agent.LaunchInput, folders []string) agent.Launch {
	var launch agent.Launch

	if !in.Subagents {
		launch = subagentsOff(a.settings, in.RunDir)
	}

	launch.Args = includeDirs(folders)

	if len(in.Skills) > 0 && !in.Edits {
		launch = withSkillPolicy(launch, in.RunDir)
	}

	return launch.WithAnswer(in)
}

// withSkillPolicy returns the launch with the policy file that lets the plan mode load a skill. The flag adds the file to the policies of the user, where --policy
// would replace them. Gemini ignores the flag on a machine whose system policy folder holds a policy.
func withSkillPolicy(launch agent.Launch, runDir string) agent.Launch {
	files := map[string]string{runPolicy: skillRule}
	maps.Copy(files, launch.Files)

	launch.Files = files
	launch.Args = slices.Concat(launch.Args, []string{"--admin-policy", filepath.Join(runDir, runPolicy)})

	return launch
}

// includeDirs returns --include-directories for each folder.
func includeDirs(folders []string) []string {
	var args []string

	for _, dir := range folders {
		args = append(args, "--include-directories", dir)
	}

	return args
}

// skillCopies maps the folder of each skill below the login folder of the run, named as its source folder, to the source folder. It is nil for no skill.
func skillCopies(skills []string) map[string]string {
	if len(skills) == 0 {
		return nil
	}

	copies := make(map[string]string, len(skills))
	for _, source := range skills {
		copies[filepath.Join(settingsFolder, skillsFolder, filepath.Base(source))] = source
	}

	return copies
}
