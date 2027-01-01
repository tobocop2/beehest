package flow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// oneCommandFlow runs one command.
const oneCommandFlow = `def main(item):
    command(name = "w", run = ["w"])
`

// runOnce runs the item of the harness to its end on an engine of its own.
func runOnce(t *testing.T, h *harness, item string) {
	t.Helper()

	engine, err := NewEngine(t.Context(), h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	defer func() { require.NoError(t, engine.Shutdown(t.Context())) }()

	_, err = engine.RunFile(item, testProject, writeFlow(t, oneCommandFlow), modeOff())
	require.NoError(t, err)
}

func TestNewEngine_ADamagedWorkflowStoreSaysToMoveItAwayAndThenRuns(t *testing.T) {
	t.Parallel()

	for name, damage := range map[string]func(t *testing.T, path string){
		"not_a_database": func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.WriteFile(path, []byte("this is not a SQLite database, and it is long enough to have a header of its own"), 0o600))
		},
		"a_folder": func(t *testing.T, path string) {
			t.Helper()
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.Mkdir(path, 0o700))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			runOnce(t, h, testItem)
			damage(t, filepath.Join(h.opts.StateDir, databaseFile))

			_, clientErr := OpenClient(t.Context(), h.opts, ReleaseDeps{})
			require.ErrorContains(t, clientErr, "open the workflow store")
			require.ErrorContains(t, clientErr, "Move dbos.db and inbox.db away with their -wal and -shm files")

			_, engineErr := NewEngine(t.Context(), h.opts, h.deps())
			require.ErrorContains(t, engineErr, "open the workflow store")

			doAsRefused(t, h, engineErr)
			runOnce(t, h, testItem)
		})
	}
}
