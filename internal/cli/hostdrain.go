package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// reasonFlag is the flag of host drain that says why.
const reasonFlag = "reason"

// HostDrains drains and resumes the build hosts that the projects declare. A refused host name is an error, and a host that fails has the error in its results.
type HostDrains interface {
	// Drain keeps new jobs off the host in each work root that a project uses there.
	Drain(ctx context.Context, cfg config.Config, host, reason string) ([]DrainResult, error)
	// Resume ends the drain of the host in each work root that a project uses there.
	Resume(ctx context.Context, cfg config.Config, host string) ([]DrainResult, error)
}

// DrainResult is the outcome in one work root of a host.
type DrainResult struct {
	Root string
	// Drained says that the root was drained before the call, and Note is the note of that drain.
	Drained bool
	Note    model.DrainNote
	// NoteErr says why the note cannot be read. The change itself is made.
	NoteErr error
	// Err says why the change is not made.
	Err error
}

// hostCommands are the commands that a person closes and opens a build host with.
type hostCommands struct {
	ctx      context.Context //nolint:containedctx // the context of the program, as in flowCommands
	env      map[string]string
	registry config.Adapters
	drains   HostDrains
}

// add adds the host command when the build has drains.
func (h hostCommands) add(root *cobra.Command) {
	if h.drains == nil {
		return
	}

	host := &cobra.Command{Use: "host", Short: "Keep new jobs off a build host, and take jobs again"}
	host.AddCommand(h.drainCommand(), h.resumeCommand())
	root.AddCommand(host)
}

func (h hostCommands) drainCommand() *cobra.Command {
	var flag, reason string

	command := &cobra.Command{
		Use:   "drain <host>",
		Short: "Keep new jobs off a build host while its running jobs end",
		Long:  "Keep new jobs off a build host. Running jobs end as usual, and a job that waits on the host does not start. The drain stays until a person runs beehest host resume. beehest status shows who drained the host, since when and why. Only a host with the provider ssh can be drained.",
		Args:  cobra.ExactArgs(1),
		PreRunE: func(*cobra.Command, []string) error {
			return checkReason(reason)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return h.run(cmd, flag, args[0], drainedText, func(cfg config.Config) ([]DrainResult, error) {
				return h.drains.Drain(h.ctx, cfg, args[0], reason)
			})
		},
	}
	addConfigFlag(command, &flag)
	command.Flags().StringVar(&reason, reasonFlag, "", "why the host is drained, one line that beehest status shows")

	return command
}

// checkReason refuses a reason that the marker of a drain cannot hold.
func checkReason(reason string) error {
	if len(reason) > model.MaxDrainReason || strings.ContainsAny(reason, "\r\n") {
		return fmt.Errorf("--%s takes one line of at most %d bytes", reasonFlag, model.MaxDrainReason)
	}

	return nil
}

func (h hostCommands) resumeCommand() *cobra.Command {
	var flag string

	command := &cobra.Command{
		Use:   "resume <host>",
		Short: "Take jobs again on a build host that a person drained",
		Long:  "End the drain of a build host, so that it takes jobs again. Each person who can log in to the host can end a drain, and the command says whose drain it ended.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return h.run(cmd, flag, args[0], resumedText, func(cfg config.Config) ([]DrainResult, error) {
				return h.drains.Resume(h.ctx, cfg, args[0])
			})
		},
	}
	addConfigFlag(command, &flag)

	return command
}

// run loads the config, makes the change and prints one line for each work root. It opens no store and no engine. A work root that failed gives exit 1.
func (h hostCommands) run(cmd *cobra.Command, flag, host string, text func(host, place string, result DrainResult) string, change func(config.Config) ([]DrainResult, error)) error {
	dir, err := config.FolderPath(h.env, flag)
	if err != nil {
		return err
	}

	cfg, problems := config.LoadFolder(dir, h.env, h.registry)
	if len(problems) > 0 {
		printLines(cmd.ErrOrStderr(), problems)

		return &ExitError{Code: exitProblems}
	}

	results, err := change(cfg)
	if err != nil {
		return err
	}

	return printDrains(cmd.OutOrStdout(), cmd.ErrOrStderr(), host, results, text)
}

// printDrains prints the outcome of each work root. The work root is named when there is more than one, and always for a failure.
func printDrains(stdout, stderr io.Writer, host string, results []DrainResult, text func(host, place string, result DrainResult) string) error {
	failed := false

	for _, result := range results {
		place := placeOf(host, result, len(results))

		// A failed write to stdout or stderr has no recovery.
		if result.Err != nil {
			failed = true
			_, _ = fmt.Fprintf(stderr, "%s did not change: %v\n", place, result.Err)

			continue
		}

		_, _ = fmt.Fprintln(stdout, text(host, place, result))
	}

	if failed {
		return &ExitError{Code: exitError}
	}

	return nil
}

// placeOf names the host, and the work root of the result when the host has more than one or the change failed.
func placeOf(host string, result DrainResult, roots int) string {
	if roots > 1 || result.Err != nil {
		return "The host " + host + " (work root " + result.Root + ")"
	}

	return "The host " + host
}

// drainedText is the line of a drain. A host that was drained before keeps its first note.
func drainedText(host, place string, result DrainResult) string {
	switch {
	case result.NoteErr != nil:
		return fmt.Sprintf("%s is drained, but its note cannot be read: %v", place, result.NoteErr)
	case result.Drained:
		return fmt.Sprintf("%s is already %s.", place, result.Note)
	}

	return fmt.Sprintf("%s is drained. Its running jobs end, and no new job starts. To take jobs again, run `beehest host resume %s`.", place, host)
}

// resumedText is the line of a resume, with the note of the drain that it ended.
func resumedText(_, place string, result DrainResult) string {
	switch {
	case result.NoteErr != nil:
		return fmt.Sprintf("%s takes jobs again. The note of its drain cannot be read: %v", place, result.NoteErr)
	case !result.Drained:
		return place + " is not drained."
	}

	return fmt.Sprintf("%s takes jobs again. It was %s.", place, result.Note)
}
