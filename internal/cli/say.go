package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/flow"
)

const sayLong = "Say something to the agent of an open run, while it works. Name the run by its item id or its run id, and give the text after it.\n" +
	"The agent reads the message during its step when its CLI takes input during a run (Claude Code does). For any other CLI the message goes into the prompt of the next step that can take it.\n" +
	"A step with edits = False takes no message, so that a review stays independent. beehest status <run> --follow shows whether the agent got the message.\n" +
	"That view also sends what you type in it: each line is one message, so a pasted text of several lines is several messages. Give a longer text to this command.\n" +
	"A run that only starts other runs, such as a round, takes no message. The command then names its open runs and sends nothing.\n" +
	"A message is no answer: beehest answer is the one way to answer a run that waits. beehest send gives a value to a recv call of the workflow.\n" +
	"The command prints the id of the message. A second message with the same --key to the same run stores nothing."

// minSayArgs is the run and one word.
const minSayArgs = 2

func (f flowCommands) sayCommand() *cobra.Command {
	var flag, key string

	command := &cobra.Command{
		Use:   "say <item or run id> [--key <key>] <text>",
		Short: "Say something to the agent of an open run",
		Long:  sayLong,
		Args:  cobra.MinimumNArgs(minSayArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return f.say(cmd, flag, args[0], flow.TalkMessage{Key: key, Sender: f.person(), Text: strings.Join(args[1:], " ")})
		},
	}
	addConfigFlag(command, &flag)
	command.Flags().StringVar(&key, "key", "", "the idempotency key: a second message with this key to the same run stores nothing")

	return command
}

// say runs beehest say: it stores the message and prints its id.
func (f flowCommands) say(cmd *cobra.Command, flag, target string, msg flow.TalkMessage) error {
	return f.withClient(cmd, flag, func(client Steering) error {
		id, err := client.Say(target, msg)
		if err != nil {
			return err
		}

		_, _ = fmt.Fprintln(cmd.OutOrStdout(), id)

		return nil
	})
}

// person is the sender of the messages from this command.
func (f flowCommands) person() string {
	return "cli:" + f.env["USER"]
}
