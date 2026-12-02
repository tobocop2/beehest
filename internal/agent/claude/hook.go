package claude

import "github.com/tobocop2/beehest/internal/agent"

// DecodeHook reads one PreToolUse event of Claude Code, the JSON that the hook gets on stdin.
func DecodeHook(input string) (agent.HookCall, error) {
	return agent.DecodePreToolUse(input, bashTool)
}
