package gemini

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
)

// skillsFolder is the folder of settingsFolder that Gemini loads the skills of the user from.
const skillsFolder = "skills"

// runPolicy is the policy file of a run in its run folder, and skillRule a rule of it: the plan mode refuses the tool that loads a skill unless a policy allows it.
const (
	runPolicy = "gemini-policy.toml"
	skillRule = "[[rule]]\ntoolName = \"activate_skill\"\ndecision = \"allow\"\npriority = 100\nmodes = [\"plan\"]\n"
)

// Plain returns the launch of a run with no sandbox. Each folder of a file of in.Write is opened to the file tools (--include-directories).
// The plan mode of a run that may not edit writes no file there, so the answer of such a run carries the outputs.
// A run that may start no subagent gets a policy that denies the subagent tool. Gemini loads each skill of in.Skills itself, from the config folder of the runner, and
// a run that may not edit gets the policy that lets it load one. A run does not start when a skill of the work folder would stand in place of one of them.
func (a *Adapter) Plain(in agent.LaunchInput) agent.Launch {
	return a.launch(in, agent.FoldersOf(in.Write))
}

// Sandbox returns the launch of Plain with the sandbox of Gemini off and its temporary files in the temporary folder of the plan.
// GEMINI_CLI_HOME names the login folder of the run, also for a runner with no config folder. A copy of each skill of in.Skills lies there, because the
// skills folder of the runner is closed to the run, and so does a settings file with a login method and nothing else: the method of the runner, or
// the method of serverLogin for a runner with a model server.
// The work folder is trusted, so a run does not start when the work folder holds a configuration that Gemini would load. The Go module cache of the plan
// is open to the file tools and to the go command of the shell. The enforcer keeps it read only.
func (a *Adapter) Sandbox(plan agent.SandboxPlan, in agent.LaunchInput) agent.Launch {
	box := a.launch(in, sandboxFolders(plan, in))
	if box.Refusal != "" {
		return box
	}

	settings, refusal := trustedRun(in)
	if refusal != "" {
		return agent.Launch{Refusal: refusal}
	}

	box.Env, box.LoginCopies = sandboxEnv(plan, box.Env), skillCopies(in.Skills)

	if settings != "" {
		box.LoginFiles = map[string]string{filepath.Join(settingsFolder, settingsName): settings}
	}

	return box
}

// sandboxFolders returns the folders that the file tools of a sandboxed run may use beside the work folder.
func sandboxFolders(plan agent.SandboxPlan, in agent.LaunchInput) []string {
	folders := agent.FoldersOf(in.Write)
	if plan.ModuleCache != "" {
		folders = append(folders, plan.ModuleCache)
	}

	return folders
}

// trustedRun returns the settings file of a run that trusts its work folder, or why that run does not start.
func trustedRun(in agent.LaunchInput) (string, string) {
	if config := workConfig(in.Dir); config != "" {
		return "", configRefusal(config)
	}

	if file := otherEnvFile(in.Dir); file != "" {
		return "", envRefusal(file)
	}

	// A model server takes one login method, whatever the runner names.
	if in.ModelServer {
		return serverLogin + "\n", ""
	}

	return loginSettings(in.ConfigDir)
}

// sandboxEnv returns the variables of a sandboxed run: its own, the ones of the confined go command of the plan, and those of launch.
func sandboxEnv(plan agent.SandboxPlan, launch map[string]string) map[string]string {
	env := map[string]string{homeVar: plan.LoginFolder(), "GEMINI_SANDBOX": "false", trustVar: "true", "TMPDIR": plan.Temp, "TMPPREFIX": filepath.Join(plan.Temp, "zsh")}
	maps.Copy(env, plan.ConfinedGoEnv())
	maps.Copy(env, launch)

	return env
}

// launch returns the launch of a run whose file tools may use folders beside the work folder.
func (a *Adapter) launch(in agent.LaunchInput, folders []string) agent.Launch {
	if file := sameNamedSkill(in.Dir, in.Skills); file != "" {
		return agent.Launch{Refusal: skillRefusal(file)}
	}

	if !in.Subagents && ignoresAdminPolicy(a.policies) {
		return agent.Launch{Refusal: subagentRefusal(a.policies)}
	}

	rules := policyRules(in)

	launch := agent.Launch{Args: includeDirs(folders)}
	if len(rules) > 0 {
		launch = withPolicy(launch, in.RunDir, strings.Join(rules, "\n"))
	}

	return launch.WithAnswer(in)
}

// policyRules returns the rules that the policy of a run needs, if any.
func policyRules(in agent.LaunchInput) []string {
	var rules []string

	if !in.Subagents {
		rules = append(rules, subagentRule)
	}

	if len(in.Skills) > 0 && !in.Edits {
		rules = append(rules, skillRule)
	}

	return rules
}

// withPolicy returns the launch with a policy file of the rules. The flag adds the file to the policies of the user, where --policy would replace them.
// Gemini ignores the flag on a machine whose system policy folder holds a policy.
func withPolicy(launch agent.Launch, runDir, rules string) agent.Launch {
	launch.Files = map[string]string{runPolicy: rules}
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
