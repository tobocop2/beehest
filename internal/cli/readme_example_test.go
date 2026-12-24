package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckWorkflow_TheFirstExampleOfTheReadmePasses(t *testing.T) {
	t.Parallel()

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	require.NoError(t, err)

	_, rest, found := strings.Cut(string(readme), "```starlark\n")
	require.True(t, found, "the README has a Starlark example")

	example, _, found := strings.Cut(rest, "\n```\n")
	require.True(t, found, "the Starlark example has an end")

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", example+"\n")

	code, _, stderr := runCheckWorkflow(t, filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, stderr)
}
