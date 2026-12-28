package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// maxContinueArgs is the base and the optional project.
const maxContinueArgs = 2

// Rounding reads, restarts and closes the rounds that the ledger holds, by base.
type Rounding interface {
	// OpenRound returns the number of the open round of the base. A base with no open round gives an error that wraps ledger.ErrNoRound.
	OpenRound(ctx context.Context, base string) (int, error)
	// CloseRound stops the open run of the round with its children and each open run of an item, gives each item the end state of its run, and closes the round. The rows stay.
	CloseRound(ctx context.Context, base string) (int, error)
	// RestartRound stops the open run of the round with its children when another build started it. The round stays open. A base with no open round gives an error that wraps ledger.ErrNoRound.
	RestartRound(ctx context.Context, base string) error
}

// roundGroup is the round command: continue, restart and close a round by its base. Continue and restart need the engine, so a build with no engine leaves them out.
func (f flowCommands) roundGroup() *cobra.Command {
	// The group takes no argument, so a command that it does not have is refused as unknown and not answered with the help.
	group := &cobra.Command{Use: "round", Short: "Continue, restart or close the round of a base branch", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() }}
	group.AddCommand(f.roundCloseCommand())

	if f.factory.Engine != nil {
		group.AddCommand(f.roundContinueCommand(), f.roundRestartCommand())
	}

	return group
}

// baseArgs checks the base branch, the first argument, before any state folder opens.
func baseArgs(_ *cobra.Command, args []string) error {
	if len(args) == 0 {
		return errors.New("give the base branch of the round first, such as integration/r2")
	}

	if !model.ValidBase(args[0]) {
		return fmt.Errorf("%q is not a branch name: use letters, digits, `.`, `_` and `-`, with `/` between parts, such as integration/r2", args[0])
	}

	return nil
}

// noRoundHint adds to the error of a round key with no open round the command that starts one.
func noRoundHint(key string, err error) error {
	if errors.Is(err, ledger.ErrNoRound) {
		return fmt.Errorf("%w. Start a round with beehest round continue %s --workflow <file>", err, model.KeyArgs(key))
	}

	return err
}

// addStreamFlag adds --stream, the stream of a round in a project with streams.
func addStreamFlag(command *cobra.Command, stream *string) {
	command.Flags().StringVar(stream, streamFlag, "", "the stream of the round, for a project with vars.round.streams (the round of a project with none takes no stream)")
}

// roundTarget returns the id of the round item of the base and the stream, and the key of its round in the ledger. An empty stream is the round item of a project with no streams.
func roundTarget(base, stream string) (item, key string, err error) {
	if stream == "" {
		return model.RoundItem(base), base, nil
	}

	if !model.ValidStreamName(stream) {
		return "", "", fmt.Errorf("%q is not a stream name: use letters, digits, `_` and `-`, the first a letter or a digit, at most 32 characters", stream)
	}

	return model.StreamItem(stream, base), model.StreamKey(stream, base), nil
}

func (f flowCommands) roundCloseCommand() *cobra.Command {
	var flag, stream string

	command := &cobra.Command{
		Use:   "close <base>",
		Short: "Stop the open round of a base and close it",
		Long: "Stop the open run of the round of a base with its children and each open run of an item of the round, as beehest cancel does, and close the round. " +
			"Each item of the round takes the end state of its run, and an item whose run is gone is marked " + string(ledger.ItemCancelled) + ". " +
			"The rows of the round stay in the ledger with the status closed. Run beehest round continue <base> --" + workflowFlag + " <file> to start a new round: its spawn opens the round with the next round number. " +
			"The command refuses a base with no open round, and a run of the round that another build started. With --" + streamFlag + " <name>, it closes the round of that stream of the base.",
		Args: func(cmd *cobra.Command, args []string) error {
			return errors.Join(cobra.ExactArgs(1)(cmd, args), baseArgs(cmd, args))
		},
		RunE: func(cmd *cobra.Command, args []string) error { return f.closeBase(cmd, args[0], flag, stream) },
	}
	addConfigFlag(command, &flag)
	addStreamFlag(command, &stream)

	return command
}

// closeBase closes the open round of the base, or of its stream when the name of a stream is given.
func (f flowCommands) closeBase(cmd *cobra.Command, base, configFlag, stream string) error {
	_, key, err := roundTarget(base, stream)
	if err != nil {
		return err
	}

	return f.withClient(cmd, configFlag, func(client Steering) error { return f.closeRound(cmd, client, key) })
}

// closeRound closes the open round of the round key and says which round it closed.
func (f flowCommands) closeRound(cmd *cobra.Command, client Rounding, key string) error {
	number, err := client.CloseRound(f.ctx, key)
	if err != nil {
		return noRoundHint(key, err)
	}

	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Round %d of base %s is closed.\n", number, roundName(key))

	return err
}

// roundName names the round of a key for the user: its base, and its stream when it has one.
func roundName(key string) string {
	stream, base := model.SplitKey(key)
	if stream == "" {
		return base
	}

	return base + " (stream " + stream + ")"
}

func (f flowCommands) roundContinueCommand() *cobra.Command {
	var flag, workflowFile, stream string

	command := &cobra.Command{
		Use:   "continue <base> [project]",
		Short: "Continue the round of a base, or start it",
		Long: "Take the round item round/<base> on, as beehest run does: an open run of the round continues with the workflow file that it pinned, and a round whose run ended starts a new run on the file that --" + workflowFlag + " names, else on " + defaultWorkflowFile + " in the current folder. " +
			"A round needs max_week_budget_usd or allow_uncapped_rounds in runners.star, else it does not start. With --" + workflowFlag + ", a base with no open round starts its first run on that file. Without it, the command refuses a base with no open round and names the base. " +
			"The spawn of the round opens the round in the ledger and records each item that it starts. " +
			"With --" + streamFlag + " <name>, the item is stream/<name>/<base>, the round of one stream of a project with vars.round.streams. A project with streams refuses round/<base>, and a project with none refuses --" + streamFlag + ".",
		Args: continueArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return f.continueRound(cmd, args, flag, workflowFile, stream)
		},
	}
	addConfigFlag(command, &flag)
	addStreamFlag(command, &stream)
	command.Flags().StringVar(&workflowFile, workflowFlag, "", "the workflow file of a round that starts (default: the file that the open run pinned)")

	return command
}

// continueArgs checks the arguments of round continue: a base and an optional project.
func continueArgs(cmd *cobra.Command, args []string) error {
	return errors.Join(cobra.RangeArgs(1, maxContinueArgs)(cmd, args), baseArgs(cmd, args))
}

// continueRound refuses a base with no open round when no workflow file is named, then runs the round item of the base.
func (f flowCommands) continueRound(cmd *cobra.Command, args []string, flag, workflowFile, stream string) error {
	item, key, err := roundTarget(args[0], stream)
	if err != nil {
		return err
	}

	if workflowFile == "" {
		err = f.withClient(cmd, flag, func(client Steering) error {
			_, openErr := client.OpenRound(f.ctx, key)

			return openErr
		})
		if err != nil {
			return noRoundHint(key, err)
		}
	}

	return f.runRoundItem(cmd, item, args[1:], flag, workflowFile)
}

// runRoundItem runs the round item, as beehest run does: an open run is joined. The rest holds the project.
func (f flowCommands) runRoundItem(cmd *cobra.Command, item string, rest []string, flag, workflowFile string) error {
	run := append([]string{item}, rest...)

	return f.run(cmd, run, flag, workflowFile, startOptions{onOpen: string(workflow.OnOpenJoin)}, false)
}

func (f flowCommands) roundRestartCommand() *cobra.Command {
	var flag, workflowFile, stream string

	command := &cobra.Command{
		Use:   "restart <base> [project]",
		Short: "Start the open round of a base again on this build",
		Long: "Cancel the open run of the round of a base with its children when another build started it, as after an update of beehest that this build cannot replay. " +
			"A round with no spending limit is refused before the cancel. " +
			"Then take the round item round/<base> on as beehest round continue does: the round starts a new run on the file that --" + workflowFlag + " names, else on " + defaultWorkflowFile + " in the current folder. " +
			"An open run of this build is not canceled: the command joins it. The round stays open in the ledger, and its spawn records each item that it starts. The command refuses a base with no open round and names the base. With --" + streamFlag + " <name>, it restarts the round of that stream of the base.",
		Args: func(cmd *cobra.Command, args []string) error {
			return errors.Join(cobra.RangeArgs(1, maxContinueArgs)(cmd, args), baseArgs(cmd, args))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return f.restartRound(cmd, args, flag, workflowFile, stream)
		},
	}
	addConfigFlag(command, &flag)
	addStreamFlag(command, &stream)
	command.Flags().StringVar(&workflowFile, workflowFlag, "", "the workflow file of the new run of the round (default: the file that an open run of this build pinned)")

	return command
}

// restartRound stops the run of the round of the base that another build started, then runs the round item of the base on this build.
func (f flowCommands) restartRound(cmd *cobra.Command, args []string, flag, workflowFile, stream string) error {
	item, key, err := roundTarget(args[0], stream)
	if err != nil {
		return err
	}

	err = f.withClient(cmd, flag, func(client Steering) error { return client.RestartRound(f.ctx, key) })
	if err != nil {
		return noRoundHint(key, err)
	}

	return f.runRoundItem(cmd, item, args[1:], flag, workflowFile)
}
