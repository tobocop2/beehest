package gemini

import (
	"os"
	"slices"
	"strings"
)

// subagentTool is the tool that starts a subagent.
const subagentTool = "invoke_agent"

// subagentRule is the policy that takes the subagent tool away. It holds in every approval mode.
const subagentRule = "[[rule]]\ntoolName = \"" + subagentTool + "\"\ndecision = \"deny\"\npriority = 100\n"

// policyExtension is the end of the name of a policy file.
const policyExtension = ".toml"

// SystemPolicies returns the folder of the system policies that Gemini reads on the system goos.
func SystemPolicies(goos string) string {
	switch goos {
	case "darwin":
		return "/Library/Application Support/GeminiCli/policies"
	case "windows":
		return `C:\ProgramData\gemini-cli\policies`
	default:
		return "/etc/gemini-cli/policies"
	}
}

// ignoresAdminPolicy reports whether Gemini ignores --admin-policy: the system policy folder holds a policy file.
// Gemini keeps the flag for a folder that it cannot list, so this does the same.
func ignoresAdminPolicy(folder string) bool {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return false
	}

	return slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.HasSuffix(e.Name(), policyExtension) })
}

// subagentRefusal says why a run that may start no subagent does not start on a machine with a system policy.
func subagentRefusal(folder string) string {
	return "this step may start no subagent, and Gemini ignores the policy that beehest adds for that, because the policy folder of this machine, " + folder +
		", holds a policy. The step did not start. Set subagents = True on the step, or run it on a machine with no policy in that folder."
}
