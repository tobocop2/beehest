package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestCheck_ReadsTheResultFieldsOfAModuleBuiltinCalledInTheDirectForm(t *testing.T) {
	t.Parallel()

	table := otherModule()

	assert.Empty(t, checkWith(t, table, "def main(item):\n    print(polish(shade = \"red\").shade)\n"), "a field of the result of the module builtin passes")
	assert.NotEmpty(t, checkWith(t, table, "def main(item):\n    print(polish(shade = \"red\").gloss)\n"), "a field that the result of the module builtin lacks is refused")
}

func TestCheckForNoRepository_ReadsTheRepositoryBuiltinsOfTheTable(t *testing.T) {
	t.Parallel()

	table := workflow.NewTable([]workflow.Decl{
		{Name: "land", NeedsRepository: true},
		{Name: "inspect", NeedsRepository: true, ExemptKeyword: "program"},
		{Name: "buff"},
	})
	file := folder(t, map[string]string{"workflow.star": "def main(item):\n    land()\n    inspect()\n    inspect(program = [\"true\"])\n    inspect(program = [])\n    buff()\n    gate()\n"}, "workflow.star")

	found := workflow.NewChecker(table).CheckNoRepository(file, "desk")

	require.Len(t, found, 3, "a builtin of the table that needs a repository is refused, one that the table does not mark is not, and gate is not marked here")
	assert.Equal(t, 2, found[0].Line)
	assert.Contains(t, found[0].Text, "land needs a repository")
	assert.Equal(t, 3, found[1].Line)
	assert.Equal(t, 5, found[2].Line, "an empty program does not exempt the call")
}
