package cli

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/stubgen"
)

const (
	outFlag = "out"

	workflowStubsLong = "Write Python stubs of the builtins of a workflow file, and of the json module, into the folder. " +
		"A Starlark language server reads the stubs to complete names and keywords and to show the doc of each builtin and keyword. " +
		"The stubs come from the builtins of this binary, so they match the check of a workflow file. " +
		"Point the server at the folder, for example `starlark-lsp start --builtin-paths <folder>`. " +
		"A file of the folder that the stubs name is replaced. " +
		"`beehest init` and the start of an engine already keep a copy of the stubs in the stubs folder of the config folder."
)

func newWorkflowCommand(modules []step.Module) *cobra.Command {
	command := &cobra.Command{
		Use:   "workflow",
		Short: "Tools for the authors of workflow files",
	}
	command.AddCommand(newWorkflowStubsCommand(modules))

	return command
}

func newWorkflowStubsCommand(modules []step.Module) *cobra.Command {
	var out string

	command := &cobra.Command{
		Use:   "stubs --" + outFlag + " <folder>",
		Short: "Write Python stubs of the workflow builtins for a Starlark language server",
		Long:  workflowStubsLong,
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeStubs(cmd, modules, out)
		},
	}
	command.Flags().StringVar(&out, outFlag, "", "the folder that receives the stubs")

	return command
}

// noArgs refuses an argument with exit code 2.
func noArgs(cmd *cobra.Command, args []string) error {
	if cobra.NoArgs(cmd, args) != nil {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "the command takes no argument")

		return &ExitError{Code: exitRefused}
	}

	return nil
}

// writeStubs writes the stubs of the modules under out and prints the path of each file.
func writeStubs(cmd *cobra.Command, modules []step.Module, out string) error {
	if out == "" {
		return errors.New("--" + outFlag + " is required. Name the folder that receives the stubs")
	}

	files, err := stubgen.Render(modules)
	if err != nil {
		return err
	}

	if err := stubgen.Write(out, files); err != nil {
		return err
	}

	for _, file := range files {
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), filepath.Join(out, filepath.FromSlash(file.Path))); err != nil {
			return err
		}
	}

	return nil
}
