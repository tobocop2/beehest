package codex

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// loadedPath is the marker that the hook creates before it runs the guard, inside the run folder.
	loadedPath = "beehest-guard-loaded"
	// hookTimeoutSeconds is the time that Codex gives the hook before it counts as failed, and a failed hook blocks the call.
	hookTimeoutSeconds = 60
)

// Guard returns the launch that makes Codex run command before each shell call of one run, through one inline hook of the flag -c.
// The hook has onFailure = "block", so a crash, a timeout, a missing program or an output that is not JSON blocks the call, as the exit code 2 does.
// The hook command creates the marker of Launch.Loaded and then runs command, so the runner sees a hook that did not load as Result.GuardMissing.
// Codex runs the hook only for a shell call, so the marker exists only after a call (LoadedOnCall): a run with no shell call owes no proof.
// --dangerously-bypass-hook-trust loads the hook with no saved trust. --ignore-user-config closes the hooks of config.toml and --ignore-rules closes the rules of the owner and the project.
// The hooks.json of the config folder is not closed by any flag: the Preflight of the profile refuses a step when it holds a hook.
// Each folder of a file of write is added as a writable root (--add-dir), with or without a command. The skills list is not used: the profile has no SkillLine.
func (Adapter) Guard(command, runDir string, write, _ []string) agent.Launch {
	launch := agent.Launch{Args: addDirs(write)}

	if command == "" {
		return launch
	}

	marker := model.ShellQuote(filepath.Join(runDir, loadedPath))

	launch.Args = append(launch.Args, "--ignore-user-config", "--ignore-rules", "--dangerously-bypass-hook-trust", "-c", hookConfig("touch "+marker+" && "+command))
	launch.Loaded, launch.Hooked, launch.LoadedOnCall = loadedPath, true, true

	return launch
}

// addDirs returns --add-dir for the folder of each file of write, once for each folder, so the sandbox lets the shell write there.
func addDirs(write []string) []string {
	var args []string

	for _, dir := range slices.Sorted(maps.Keys(foldersOf(write))) {
		args = append(args, "--add-dir", dir)
	}

	return args
}

// foldersOf returns the set of the folders that hold the files.
func foldersOf(files []string) map[string]struct{} {
	set := make(map[string]struct{}, len(files))

	for _, file := range files {
		set[filepath.Dir(file)] = struct{}{}
	}

	return set
}

// Sandbox returns the launch of Guard. The profile has no Sandbox, so the runner never asks for a plan.
func (a Adapter) Sandbox(_ agent.SandboxPlan, guard, runDir string, write, skills []string) agent.Launch {
	return a.Guard(guard, runDir, write, skills)
}

// hookConfig returns the value of -c for the PreToolUse hook on the shell tool. A JSON string is a valid TOML string, so the encoder quotes the command.
func hookConfig(command string) string {
	quoted, _ := json.Marshal(command) //nolint:errcheck,errchkjson // a string always encodes

	return `hooks.PreToolUse=[{matcher="` + shellTool + `",hooks=[{type="command",command=` + string(quoted) +
		`,timeout=` + strconv.Itoa(hookTimeoutSeconds) + `,onFailure="block"}]}]`
}
