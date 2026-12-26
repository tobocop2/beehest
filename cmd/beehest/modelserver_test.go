package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
)

func TestAdapters_OnlyARunnerOfCodexOrGeminiTakesAModelServer(t *testing.T) {
	t.Parallel()

	registered := newAdapters(beadstest.NewBd(t), nil, nil).registry()
	takes := map[string]bool{"claude": false, "codex": true, "gemini": true, "opencode": false}
	require.Len(t, registered.Agents, len(takes), "a new agent says here whether its runner takes a base_url")

	for agent, accepts := range takes {
		dir := t.TempDir()
		line := fmt.Sprintf("runner(name = \"r\", agent = %q, base_url = \"http://127.0.0.1:4000\")\n", agent)
		require.NoError(t, os.WriteFile(filepath.Join(dir, config.RunnersFileName), []byte(line), 0o600))

		got, err := config.LoadRunners(dir, registered)
		if accepts {
			require.NoError(t, err, agent)
			assert.Equal(t, "http://127.0.0.1:4000", got[0].BaseURL, agent)

			continue
		}

		require.ErrorContains(t, err, "takes no `base_url`. Only a runner of these agents takes one: codex, gemini.", agent)
	}
}

func TestAdapters_TheLocalModelExampleConfigAndWorkflowCheck(t *testing.T) {
	t.Parallel()

	example := filepath.Join("..", "..", "examples", "local-model-cli")

	for _, project := range []string{"project-gemini.star", "project-codex.star"} {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "projects"), 0o700))

		for from, to := range map[string]string{filepath.Join("config", "runners.star"): config.RunnersFileName, project: filepath.Join("projects", "hello.star")} {
			body, err := os.ReadFile(filepath.Join(example, from)) //nolint:gosec // the test reads the example files of the repository
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, to), body, 0o600)) //nolint:gosec // the destination is in the test folder
		}

		for _, args := range [][]string{{"check", "config", "--config", dir}, {"check", "workflow", filepath.Join(example, "workflow.star")}} {
			env := map[string]string{"HOME": t.TempDir()}

			var out, errOut bytes.Buffer

			code := cli.Execute(context.Background(), args, buildInfo(env, "dev", flowFactory()), env, &out, &errOut)
			assert.Zero(t, code, "%s %v: %s%s", project, args, out.String(), errOut.String())
		}
	}
}
