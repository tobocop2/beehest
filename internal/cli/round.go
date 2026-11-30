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

// noRoundHint adds to the error of a base with no open round the command that starts one.
func noRoundHint(base string, err error) error {
	if errors.Is(err, ledger.ErrNoRound) {
		return fmt.Errorf("%w. Start a round with beehest round continue %s --workflow <file>", err, base)
	}

	return err
}

func (f flowCommands) roundCloseCommand() *cobra.Command {
	var flag string

	command := &cobra.Command{
		Use:   "close <base>",
		Short: "Stop the open round of a base and close it",
		Long: "Stop the open run of the round of a base with its children and each open run of an item of the round, as beehest cancel does, and close the round. " +
			"Each item of the round takes the end state of its run, and an item whose run is gone is marked " + string(ledger.ItemCancelled) + ". " +
			"The rows of the round stay in the ledger with the status closed. Run beehest round continue <base> --" + workflowFlag + " <file> to start a new round: its spawn opens the round with the next round number. " +
			"The command refuses a base with no open round, and a run of the round that another build started.",
		Args: func(cmd *cobra.Command, args []string) error {
			return errors.Join(cobra.ExactArgs(1)(cmd, args), baseArgs(cmd, args))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return f.withClient(cmd, flag, func(client Steering) error { return f.closeRound(cmd, client, args[0]) })
		},
	}
	addConfigFlag(command, &flag)

	return command
}

// closeRound closes the open round of the base and says which round it closed.
func (f flowCommands) closeRound(cmd *cobra.Command, client Rounding, base string) error {
	number, err := client.CloseRound(f.ctx, base)
	if err != nil {
		return noRoundHint(base, err)
	}

	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Round %d of base %s is closed.\n", number, base)

	return err
}

func (f flowCommands) roundContinueCommand() *cobra.Command {
	var flag, workflowFile string

	command := &cobra.Command{
		Use:   "continue <base> [project]",
		Short: "Continue the round of a base, or start it",
		Long: "Take the round item round/<base> on, as beehest run does: an open run of the round continues with the workflow file that it pinned, and a round whose run ended starts a new run on the file that --" + workflowFlag + " names, else on " + defaultWorkflowFile + " in the current folder. " +
			"With --" + workflowFlag + ", a base with no open round starts its first run on that file. Without it, the command refuses a base with no open round and names the base. " +
			"The spawn of the round opens the round in the ledger and records each item that it starts.",
		Args: func(cmd *cobra.Command, args []string) error {
			return errors.Join(cobra.RangeArgs(1, maxContinueArgs)(cmd, args), baseArgs(cmd, args))
		},
		RunE: func(cmd *cobra.Command, args []string) error { return f.continueRound(cmd, args, flag, workflowFile) },
	}
	addConfigFlag(command, &flag)
	command.Flags().StringVar(&workflowFile, workflowFlag, "", "the workflow file of a round that starts (default: the file that the open run pinned)")

	return command
}

// continueRound refuses a base with no open round when no workflow file is named, then runs the round item of the base.
func (f flowCommands) continueRound(cmd *cobra.Command, args []string, flag, workflowFile string) error {
	base := args[0]

	if workflowFile == "" {
		err := f.withClient(cmd, flag, func(client Steering) error {
			_, err := client.OpenRound(f.ctx, base)

			return err
		})
		if err != nil {
			return noRoundHint(base, err)
		}
	}

	return f.runRoundItem(cmd, args, flag, workflowFile)
}

// runRoundItem runs the round item of the base, the first argument, as beehest run does: an open run is joined.
func (f flowCommands) runRoundItem(cmd *cobra.Command, args []string, flag, workflowFile string) error {
	run := append([]string{model.RoundItem(args[0])}, args[1:]...)

	return f.run(cmd, run, flag, workflowFile, startOptions{onOpen: string(workflow.OnOpenJoin)}, false)
}

func (f flowCommands) roundRestartCommand() *cobra.Command {
	var flag, workflowFile string

	command := &cobra.Command{
		Use:   "restart <base> [project]",
		Short: "Start the open round of a base again on this build",
		Long: "Cancel the open run of the round of a base with its children when another build started it, as after an update of beehest that this build cannot replay. " +
			"Then take the round item round/<base> on as beehest round continue does: the round starts a new run on the file that --" + workflowFlag + " names, else on " + defaultWorkflowFile + " in the current folder. " +
			"An open run of this build is not canceled: the command joins it. The round stays open in the ledger, and its spawn records each item that it starts. The command refuses a base with no open round and names the base.",
		Args: func(cmd *cobra.Command, args []string) error {
			return errors.Join(cobra.RangeArgs(1, maxContinueArgs)(cmd, args), baseArgs(cmd, args))
		},
		RunE: func(cmd *cobra.Command, args []string) error { return f.restartRound(cmd, args, flag, workflowFile) },
	}
	addConfigFlag(command, &flag)
	command.Flags().StringVar(&workflowFile, workflowFlag, "", "the workflow file of the new run of the round (default: the file that an open run of this build pinned)")

	return command
}

// restartRound stops the run of the round of the base that another build started, then runs the round item of the base on this build.
func (f flowCommands) restartRound(cmd *cobra.Command, args []string, flag, workflowFile string) error {
	err := f.withClient(cmd, flag, func(client Steering) error { return client.RestartRound(f.ctx, args[0]) })
	if err != nil {
		return noRoundHint(args[0], err)
	}

	return f.runRoundItem(cmd, args, flag, workflowFile)
}
