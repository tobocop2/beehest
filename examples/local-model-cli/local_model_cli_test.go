package localmodelcli_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/step"
)

func TestLoadFolder_EachProjectOfTheExampleLoadsWithItsTwoRunners(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	adapters := config.Adapters{
		Trackers: map[model.TrackerName]*config.Entry{"local": {}},
		Claims:   map[model.ClaimsName]*config.Entry{"local": {}},
		Agents:   map[model.Agent]*config.Entry{"codex": {BaseURL: true}, "gemini": {BaseURL: true}},
	}

	for file, sandbox := range map[string]model.SandboxMode{"project-gemini.star": model.SandboxOn, "project-codex.star": model.SandboxOff} {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "projects"), 0o700))

		for from, to := range map[string]string{filepath.Join("config", "runners.star"): config.RunnersFileName, file: filepath.Join("projects", "hello.star")} {
			body, err := os.ReadFile(from) //nolint:gosec // the test reads the files of its example
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, to), body, 0o600)) //nolint:gosec // the destination is in the test folder
		}

		cfg, problems := config.LoadFolder(dir, nil, adapters)

		require.Empty(t, problems, file)
		require.Len(t, cfg.Runners, 2, file)
		assert.Equal(t, sandbox, cfg.Projects["hello"].Project.Sandbox, file)

		for _, runner := range cfg.Runners {
			assert.NotEmpty(t, runner.BaseURL, runner.Name)
			assert.Equal(t, "LOCAL_MODEL_KEY", runner.APIKeyEnv, runner.Name)
		}
	}
}

func TestCheckWorkflow_ExitsZeroForTheLocalModelWorkflow(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "workflow", "workflow.star"}, cli.BuildInfo{Registry: config.Adapters{}, Version: "x", Modules: []step.Module{flow.StepModule()}}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 0, code, stderr.String())
}
