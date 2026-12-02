package codex

import "github.com/tobocop2/beehest/internal/agent"

// shellTool is the name that Codex gives its shell tool in a hook event.
const shellTool = "Bash"

// DecodeHook reads one PreToolUse event of Codex, the JSON that the hook gets on stdin. The shape is the one of Claude Code.
func DecodeHook(input string) (agent.HookCall, error) {
	return agent.DecodePreToolUse(input, shellTool)
}
