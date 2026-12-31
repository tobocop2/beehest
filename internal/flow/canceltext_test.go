package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDocPins_EachTextAboutCanceledRunsNamesTheJobAtItsTimeLimit(t *testing.T) {
	t.Parallel()

	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "design", "workflow-files.md"))
	require.NoError(t, err)

	_, after, found := strings.Cut(string(guide), "- A canceled run of another event")
	require.True(t, found, "workflow-files.md has no line on a canceled run of another event")

	bullet, _, _ := strings.Cut(after, "\n")

	for name, text := range map[string]string{"the help text of pr_checks": docRows()["builtin pr_checks"], "workflow-files.md": bullet} {
		assert.Contains(t, text, "reached its time limit", name)
	}
}
