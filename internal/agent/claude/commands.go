package claude

import (
	"strings"

	"github.com/tobocop2/beehest/internal/chatcommands"
)

// CommandPath returns the path of the plugin file of a chat command, relative to the plugin folder of the repository.
func CommandPath(c chatcommands.Command) string {
	return "skills/" + c.Name + "/SKILL.md"
}

// RenderCommand returns the plugin file of a chat command. The file is a skill that only the user starts, with the beehest subcommands of the command pre-approved.
func RenderCommand(c chatcommands.Command) string {
	tools := make([]string, len(c.Runs))
	for i, sub := range c.Runs {
		tools[i] = "Bash(beehest " + sub + ":*)"
	}

	var out strings.Builder
	out.WriteString("---\ndescription: " + c.Help + "\n")
	out.WriteString("argument-hint: " + c.ArgHint + "\n")
	out.WriteString("allowed-tools: " + strings.Join(tools, ", ") + "\n")
	out.WriteString("disable-model-invocation: true\n---\n\n")
	out.WriteString(c.Text(func(name string) string { return "/beehest:" + name }))

	return out.String()
}
