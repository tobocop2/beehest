package opencode

import (
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/chatcommands"
)

// CommandPath returns the path of the command file of a chat command, relative to the OpenCode folder of the repository.
// The name has a beehest- prefix because a colon in a file name is not portable.
func CommandPath(c chatcommands.Command) string {
	return "commands/beehest-" + c.Name + ".md"
}

// RenderCommand returns the command file of a chat command. OpenCode has no tool allow list, so the frontmatter holds the description only.
// The description is a double-quoted string, which YAML reads as it is, because the argument hint can hold a colon or a bracket.
func RenderCommand(c chatcommands.Command) string {
	description := strconv.Quote(c.Help + ". Arguments: " + c.ArgHint)

	return "---\ndescription: " + description + "\n---\n\n" + strings.TrimSpace(c.Text(func(name string) string { return "/beehest-" + name })) + "\n"
}
