// Package chatcommands is the one list of the chat commands of beehest. Each agent adapter renders the list into the command files of its agent CLI.
package chatcommands

import (
	_ "embed" // the body of each command is a Markdown file in body/
	"strings"
)

// Command is one chat command: the help text, the beehest subcommands it runs, and the Markdown body that the agent follows.
// A body writes the arguments as $ARGUMENTS and another command as {{cmd name}}.
type Command struct {
	Name    string
	Help    string
	ArgHint string

	// Runs lists the beehest subcommands that the body runs, such as "item add". An agent that has a tool allow list pre-approves exactly these.
	Runs []string
	Body string
}

var (
	//go:embed body/queue.md
	queueBody string
	//go:embed body/run.md
	runBody string
	//go:embed body/status.md
	statusBody string
	//go:embed body/answer.md
	answerBody string
	//go:embed body/cancel.md
	cancelBody string
)

// runSub is the beehest subcommand run, that two commands run.
const runSub = "run"

// All returns the chat commands in the order that the docs list them.
func All() []Command {
	return []Command{
		{Name: "queue", Help: "Add an item to the backlog of an beehest project that has the local tracker", ArgHint: "<project> <id> <title>", Runs: []string{"item add"}, Body: queueBody},
		{Name: "run", Help: "Start an beehest run for an item, or continue its open run", ArgHint: "<item> [project] [--workflow <file>]", Runs: []string{runSub, "resume", "fork"}, Body: runBody},
		{Name: "status", Help: "Show the beehest runs and the questions that wait for an answer", ArgHint: "[--config <folder>]", Runs: []string{"status"}, Body: statusBody},
		{Name: "answer", Help: "Answer the question of a paused beehest item", ArgHint: "<item> <text>", Runs: []string{"answer"}, Body: answerBody},
		{Name: "cancel", Help: "Stop the open beehest run of an item", ArgHint: "<item>", Runs: []string{"cancel", "resume", runSub}, Body: cancelBody},
	}
}

// Text returns the body with each {{cmd name}} replaced by slash(name), the slash command of that name in the agent CLI.
func (c Command) Text(slash func(name string) string) string {
	var pairs []string
	for _, other := range All() {
		pairs = append(pairs, "{{cmd "+other.Name+"}}", slash(other.Name))
	}

	return strings.NewReplacer(pairs...).Replace(c.Body)
}
