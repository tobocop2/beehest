package lanes_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/store/local"
)

func TestLoadFolder_TheLanesConfigAndProjectLoad(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	for from, to := range map[string]string{"config/runners.star": "runners.star", "project.star": "projects/lanes.star"} {
		text, err := os.ReadFile(from)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, to)), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, to), text, 0o600)) //nolint:gosec // a test writes under its own temporary folder
	}

	block := ssh.Block()
	adapters := config.Adapters{
		Trackers: map[model.TrackerName]*config.Entry{local.Tracker: {}},
		Claims:   map[model.ClaimsName]*config.Entry{local.Claims: {}},
		Hosts:    map[model.HostProvider]*config.Entry{ssh.Name: {Admission: true, Block: &block}},
		Agents:   map[model.Agent]*config.Entry{claude.Name: {}},
	}
	cfg, problems := config.LoadFolder(dir, nil, adapters)

	require.Empty(t, problems)
	require.Equal(t, 4, cfg.Agents.MaxConcurrent)
	require.Equal(t, "build", cfg.Projects["lanes"].BuildHost)
}

// The dry run has one fixed item and an agent that makes no commit, so each child entry runs to its first guard and stops there.
func TestDryRun_EachChildEntryRunsToItsFirstGuard(t *testing.T) {
	t.Parallel()

	for entry, want := range map[string]string{
		"implement": "before it made a commit",
		"review":    "the pin is",
	} {
		t.Run(entry, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			modules := []step.Module{flow.StepModule(), mutation.StepModule()}
			err := flow.DryRun(t.Context(), modules, "workflow.star", "12", nil, &out, flow.WithEntry(entry))

			require.ErrorContains(t, err, want, out.String())
		})
	}
}

func TestDryRun_TheCoordinatorRefusesALineThatIsNotANumberAndASlug(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	modules := []step.Module{flow.StepModule(), mutation.StepModule()}
	err := flow.DryRun(t.Context(), modules, "workflow.star", "12", nil, &out)

	require.ErrorContains(t, err, "line 1 of the queue needs a number, a tab and a slug")
}
