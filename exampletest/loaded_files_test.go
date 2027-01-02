package examples_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/step"
)

// A small workflow loads no review method: each Starlark file that it loads, directly or through another file, is listed here.
func TestExamples_ASmallWorkflowLoadsOnlyTheListedFiles(t *testing.T) {
	t.Parallel()

	checker, err := flow.CheckerOf([]step.Module{flow.StepModule()})
	require.NoError(t, err)

	gateReads := []string{"@beehest//claims.star", "@beehest//gate.star", "@beehest//hold.star", "workflow.star"}

	for name, folder := range map[string]string{
		"beehest init":   filepath.Join("..", "internal", "cli", "initfiles"),
		"local":          "../examples/local",
		"opencode-local": "../examples/opencode-local",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			pinned, err := checker.Pin(filepath.Join(folder, "workflow.star"))
			require.NoError(t, err)

			var loaded []string

			for _, file := range pinned {
				if strings.HasSuffix(file.Path, ".star") {
					loaded = append(loaded, file.Path)
				}
			}

			assert.Equal(t, gateReads, loaded)
		})
	}
}
