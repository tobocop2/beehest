package codex

import (
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/chatcommands"
)

// skillPrefix starts the name of each chat command skill, so the call reads $beehest-status.
const skillPrefix = "beehest-"

// arguments is what the text of a skill says in place of $ARGUMENTS, which Codex does not replace.
const arguments = "<arguments>"

// policy is the file that stops the model from starting a command skill on its own.
const policy = "policy:\n  allow_implicit_invocation: false\n"

// CommandFiles returns the files of the skill of a chat command, by path relative to the Codex plugin folder of the repository: the skill and its policy.
func CommandFiles(c chatcommands.Command) map[string]string {
	folder := "skills/" + skillPrefix + c.Name + "/"

	return map[string]string{folder + "SKILL.md": renderSkill(c), folder + "agents/openai.yaml": policy}
}

// renderSkill returns the SKILL.md of a chat command. Codex has no custom slash command, so the command is a skill that the user calls as $beehest-<name>.
// The description is a double-quoted string, which YAML reads as it is, because the argument hint can hold a colon or a bracket.
func renderSkill(c chatcommands.Command) string {
	text := c.Text(func(name string) string { return "$" + skillPrefix + name })
	text = strings.ReplaceAll(text, "$ARGUMENTS", arguments)
	call := "$" + skillPrefix + c.Name

	var out strings.Builder

	out.WriteString("---\nname: " + skillPrefix + c.Name + "\n")
	out.WriteString("description: " + strconv.Quote(c.Help+". Arguments: "+c.ArgHint) + "\n---\n\n")
	out.WriteString("This is the chat command beehest " + c.Name + ". The user calls it with `" + call + "`. The arguments are the words after the call in the message of the user, and the text below writes them as " + arguments + ".\n\n")
	out.WriteString(strings.TrimSpace(text) + "\n")

	return out.String()
}
