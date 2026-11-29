package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestCheckParentReads_NamesEachItemReadOfParent(t *testing.T) {
	t.Parallel()

	main := "load(\"//lib.star\", \"up\")\ndef main(item):\n    item_read(of = \"parent\")\n    item_read(\"parent\", name = \"second\")\n    up()\n"
	lib := "def up():\n    return item_read(name = \"third\", of = \"parent\")\n"
	file := folder(t, map[string]string{"workflow.star": main, "lib.star": lib}, "workflow.star")

	found := workflow.FixtureChecker().CheckParentReads(file, "desk", "cards")

	require.Len(t, found, 3)
	assert.Equal(t, 3, found[0].Line)
	assert.Equal(t, 4, found[1].Line)
	assert.Contains(t, found[2].File, "lib.star")
	assert.Equal(t, 2, found[2].Line)

	for _, one := range found {
		assert.Contains(t, one.Text, "item_read reads a parent, and project desk uses the tracker \"cards\"")
		assert.Contains(t, one.Text, "Remove the call, or use the \"local\", \"beads\" or \"github\" tracker.")
	}
}

func TestCheckParentReads_LeavesTheSelfReadAndADefinedName(t *testing.T) {
	t.Parallel()

	text := "def main(item):\n    item_read()\n    item_read(of = \"self\")\n    item_read(of = item)\n    item_read(of = 5)\n"
	file := folder(t, map[string]string{"workflow.star": text}, "workflow.star")

	assert.Empty(t, workflow.FixtureChecker().CheckParentReads(file, "desk", "cards"), "a self read, a computed value and a number are not parent reads")

	shadow := "def item_read(of):\n    return of\ndef main(item):\n    item_read(of = \"parent\")\n"
	file = folder(t, map[string]string{"workflow.star": shadow}, "workflow.star")

	assert.Empty(t, workflow.FixtureChecker().CheckParentReads(file, "desk", "cards"), "a function that the file defines is not the builtin")
}
