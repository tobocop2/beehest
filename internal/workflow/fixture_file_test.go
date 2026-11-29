package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestFixture_NamesEachBuiltinOnceAndMarksOnlyBuiltinsOfItsList(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}

	for _, name := range workflow.FixtureBuiltins() {
		assert.False(t, seen[name], "%s is named twice", name)
		seen[name] = true
	}

	for name := range workflow.FixtureRepository() {
		assert.True(t, seen[name], "%s needs a repository and is not in the list", name)
	}

	table := workflow.FixtureTable()

	for name := range seen {
		assert.True(t, table.Has(name), name)
	}
}
