package step_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

func TestRegistry_TheTableMarksTheBuiltinsThatNeedARepository(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{{Name: "m", Builtins: []step.Builtin{
		{Name: "land", NeedsRepository: true, ExemptKeyword: "program"},
		{Name: "buff"},
	}}})
	require.NoError(t, err)

	file := filepath.Join(t.TempDir(), "workflow.star")
	require.NoError(t, os.WriteFile(file, []byte("def main(item):\n    land()\n    land(program = [\"true\"])\n    buff()\n"), 0o600))

	found := workflow.NewChecker(registry.Table()).CheckNoRepository(file, "desk")

	require.Len(t, found, 1, "the call of land that names no program is refused, the call that names one and buff are not")
	assert.Equal(t, 2, found[0].Line)
}
