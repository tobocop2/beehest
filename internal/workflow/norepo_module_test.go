package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestCheckForNoRepository_RefusesABuiltinThatTheFlowModuleMarksAndTheOldListLacked(t *testing.T) {
	t.Parallel()

	file := folder(t, map[string]string{"workflow.star": "def main(item):\n    push(name = \"p\")\n    pr_open(name = \"o\")\n    agent(prompt = \"p\", name = \"a\")\n"}, "workflow.star")

	found := workflow.FixtureChecker().CheckNoRepository(file, "desk")

	require.Len(t, found, 2)
	assert.Contains(t, found[0].Text, "push needs a repository")
	assert.Contains(t, found[1].Text, "pr_open needs a repository")
}
