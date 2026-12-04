package gemini

import "github.com/tobocop2/beehest/internal/agent"

// shellTool is the name that Gemini gives its shell tool in a hook event and in the output stream.
const shellTool = "run_shell_command"

// DecodeHook reads one BeforeTool event of Gemini, the JSON that the hook gets on stdin. The shape matches the PreToolUse event of Claude Code.
func DecodeHook(input string) (agent.HookCall, error) {
	return agent.DecodePreToolUse(input, shellTool)
}
