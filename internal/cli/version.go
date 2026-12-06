package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// newVersionCommand builds the command that prints the build version, the same line as the version flag of the root.
func newVersionCommand(version string) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version of this build",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", commandName, version)

			return err
		},
	}
}
