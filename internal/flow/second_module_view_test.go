package flow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/step"
)

func secondModule() step.Module {
	return step.Module{Name: "extra", Builtins: []step.Builtin{{Name: "extra_step"}}}
}

func TestClient_ChecksAFileAgainstTheBuiltinsOfItsModuleList(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "workflow.star")
	require.NoError(t, os.WriteFile(file, []byte("def main(item):\n    extra_step()\n"), 0o600))

	with := newHarness(t)
	with.opts.Modules = []step.Module{StepModule(), secondModule()}

	client, err := OpenClient(t.Context(), with.opts, ReleaseDeps{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	_, err = client.checker.Pin(file)
	require.NoError(t, err, "the client knows the builtin of the second module")

	without := newHarness(t)

	bare, err := OpenClient(t.Context(), without.opts, ReleaseDeps{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, bare.Close()) })

	_, err = bare.checker.Pin(file)
	require.Error(t, err, "the client refuses a name that its list lacks")
}

func TestStore_TheStepViewOfTheClientAndTheEngineReadsTheBuiltinsOfTheModuleList(t *testing.T) {
	t.Parallel()

	with := newHarness(t)
	with.opts.Modules = []step.Module{StepModule(), secondModule()}

	client, err := OpenClient(t.Context(), with.opts, ReleaseDeps{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	assert.Contains(t, client.store().registry.Names(), "extra_step", "the view of the client")

	other := newHarness(t)
	other.opts.Modules = []step.Module{StepModule(), secondModule()}

	assert.Contains(t, idleEngine(t, other).store().registry.Names(), "extra_step", "the view of the engine")

	bare := newHarness(t)

	assert.NotContains(t, idleEngine(t, bare).store().registry.Names(), "extra_step", "a name that the list lacks is no builtin of the view")
}
