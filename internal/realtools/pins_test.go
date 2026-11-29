package realtools_test

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

// pinnedTool is a tool of the suite and the version that scripts/install-real-tools.sh installs. The binary is a name found on PATH or a path.
type pinnedTool struct {
	name    string
	binary  string
	version string
}

// pinnedTools returns the three tools that the suite runs, each with its pin.
func pinnedTools() []pinnedTool {
	return []pinnedTool{
		{name: "gh", binary: "gh", version: pinnedGh},
		{name: "bd", binary: "bd", version: pinnedBd},
		{name: "claude", binary: "claude", version: pinnedClaude},
	}
}

var versionNumber = regexp.MustCompile(`\d+\.\d+\.\d+`)

// pinProblems runs --version of each tool and returns one plain line for each tool that is missing or not at its pin. An empty result means the three tools are the pinned ones.
func pinProblems(ctx context.Context, tools []pinnedTool) []string {
	var problems []string

	for _, tool := range tools {
		done := proc.NewExecRunner(tool.binary, "").Run(ctx, []string{"--version"})
		found := versionNumber.FindString(done.Stdout)

		switch {
		case done.ExitCode == 127:
			problems = append(problems, fmt.Sprintf("real-tools: %s is missing from PATH: run make test-real-tools to install the pinned %s", tool.name, tool.version))
		case done.ExitCode != 0:
			problems = append(problems, fmt.Sprintf("real-tools: %s --version exited with %d: %s", tool.name, done.ExitCode, done.Stderr))
		case found == "":
			problems = append(problems, fmt.Sprintf("real-tools: %s prints no version: %q", tool.name, strings.TrimSpace(done.Stdout)))
		case found != tool.version:
			problems = append(problems, fmt.Sprintf("real-tools: %s %s is not the pin %s", tool.name, found, tool.version))
		}
	}

	return problems
}

// fakeTool writes a program with the shell commands in body and returns its path.
func fakeTool(t *testing.T, name, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, exectest.Write(path, "#!/bin/sh\n"+body+"\n"))

	return path
}

func TestPinProblems_NamesEachToolThatIsMissingOrNotAtItsPin(t *testing.T) {
	t.Parallel()
	requireSwitch(t)

	tests := []struct {
		name string
		tool pinnedTool
		want string
	}{
		{"accepts_the_pin", pinnedTool{"gh", fakeTool(t, "gh", "echo 'gh version 2.101.0 (2026-11-01)'"), "2.101.0"}, ""},
		{"refuses_another_version", pinnedTool{"bd", fakeTool(t, "bd", "echo 'bd version 9.9.9 (fake)'"), "1.3.2"}, "real-tools: bd 9.9.9 is not the pin 1.3.2"},
		{"refuses_a_missing_tool", pinnedTool{"claude", filepath.Join(t.TempDir(), "claude"), "2.1.285"}, "real-tools: claude is missing from PATH: run make test-real-tools to install the pinned 2.1.285"},
		{"refuses_an_answer_without_a_version", pinnedTool{"gh", fakeTool(t, "gh", "echo 'no number here'"), "2.101.0"}, `real-tools: gh prints no version: "no number here"`},
		{"refuses_a_failing_version_call", pinnedTool{"bd", fakeTool(t, "bd", "exit 3"), "1.3.2"}, "real-tools: bd --version exited with 3: "},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := pinProblems(t.Context(), []pinnedTool{test.tool})

			if test.want == "" {
				assert.Empty(t, got)

				return
			}

			assert.Equal(t, []string{test.want}, got)
		})
	}
}
