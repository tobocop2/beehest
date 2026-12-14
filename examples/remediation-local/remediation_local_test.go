package remediationlocal_test

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/step"
)

// promptCap is the most bytes of one prompt file: about 1,500 tokens at four bytes a token. A small local model follows a short prompt.
const promptCap = 6000

// stepLine reads one entry of the table STEPS of workflow.star: the step name and its runner.
var stepLine = regexp.MustCompile(`(?m)^    "(\w+)": \{"model": \w+, "runner": "([^"]*)", "family": "[^"]+"\},$`)

func prompts(t *testing.T) []string {
	t.Helper()

	var found []string

	require.NoError(t, filepath.WalkDir("prompts", func(path string, entry fs.DirEntry, err error) error {
		require.NoError(t, err)

		if !entry.IsDir() && strings.HasSuffix(path, ".md") {
			found = append(found, path)
		}

		return nil
	}))

	return found
}

func TestPrompts_EachPromptStaysUnderTheCapAndTellsTheModelToSearchWithLilbee(t *testing.T) {
	t.Parallel()

	found := prompts(t)
	require.Len(t, found, 8, "plan, implement, fix and five review passes")

	for _, path := range found {
		text, err := os.ReadFile(path) //nolint:gosec // the test reads the prompt files of this example
		require.NoError(t, err)

		require.LessOrEqual(t, len(text), promptCap, "%s is longer than the cap", path)
		require.Contains(t, string(text), "`lilbee_search`", "%s tells the model to find code with lilbee_search", path)
		require.Contains(t, string(text), "Do not read whole files.", path)
	}
}

func TestWorkflow_EveryAgentStepNamesARunnerThatTheRunnersFileDeclares(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile("workflow.star")
	require.NoError(t, err)

	calls := regexp.MustCompile(`(?m)^[^#\n]*\bagent\(`).FindAll(text, -1)
	require.Len(t, calls, 1, "every agent step goes through the helper call, which reads the step table")
	require.Contains(t, string(text), `agent(name = name, model = entry["model"], runner = entry["runner"], **kwargs)`)

	runners, err := os.ReadFile(filepath.Join("config", "runners.star"))
	require.NoError(t, err)

	steps := stepLine.FindAllSubmatch(text, -1)
	require.Len(t, steps, 4, "plan, implement, fix and review")

	for _, entry := range steps {
		require.NotEmpty(t, string(entry[2]), "the step %s names a runner: the pool never picks OpenCode", entry[1])
		require.Contains(t, string(runners), `name = "`+string(entry[2])+`"`, "the runners file declares the runner of the step %s", entry[1])
	}
}

func TestCheckWorkflow_ExitsZeroForTheRemediationLocalWorkflow(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "workflow", "workflow.star"}, cli.BuildInfo{Registry: config.Adapters{}, Version: "x", Modules: []step.Module{flow.StepModule()}}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 0, code, stderr.String())
	require.Empty(t, stdout.String())
	require.Empty(t, stderr.String())
}
