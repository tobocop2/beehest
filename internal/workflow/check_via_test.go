package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestCheck_WaitViaNeedsForgeRefusesEachWaitThatNamesPeopleInAProjectWithNoForge(t *testing.T) {
	t.Parallel()

	file := folder(t, map[string]string{"workflow.star": "def main(item):\n    wait(question = \"a\")\n    wait(question = \"b\", to = [\"ana\"], via = 3)\n    wait(question = \"c\", to = [\"bo\"], via = 3)\n"}, "workflow.star")

	found := workflow.FixtureChecker().CheckWaitNeedsForge(file, "desk")

	require.Len(t, found, 2)
	assert.Equal(t, 3, found[0].Line)
	assert.Equal(t, 4, found[1].Line)
	assert.Contains(t, found[0].Text, "Project desk has no forge")
	assert.Contains(t, found[0].Text, "Set `forge` in the project file")
}

func TestCheck_WaitViaNeedsForgeAcceptsAWaitThatNamesNoPeople(t *testing.T) {
	t.Parallel()

	file := folder(t, map[string]string{"workflow.star": "def main(item):\n    wait(question = \"a\", timeout = \"1h\")\n"}, "workflow.star")

	assert.Empty(t, workflow.FixtureChecker().CheckWaitNeedsForge(file, "desk"))
}

func TestCheck_WaitViaNeedsForgeIgnoresAFunctionNamedWait(t *testing.T) {
	t.Parallel()

	file := folder(t, map[string]string{"workflow.star": "def wait(to):\n    return to\ndef main(item):\n    wait(to = [\"ana\"])\n"}, "workflow.star")

	assert.Empty(t, workflow.FixtureChecker().CheckWaitNeedsForge(file, "desk"))
}

func TestCheck_WaitViaNeedsForgeReadsALoadedFileAndNamesIt(t *testing.T) {
	t.Parallel()

	file := folder(t, map[string]string{
		"workflow.star": "load(\"//ask.star\", \"ask\")\ndef main(item):\n    ask()\n",
		"ask.star":      "def ask():\n    wait(question = \"q\", to = [\"ana\"], via = 2)\n",
	}, "workflow.star")

	found := workflow.FixtureChecker().CheckWaitNeedsForge(file, "desk")

	require.Len(t, found, 1)
	assert.Contains(t, found[0].File, "ask.star")
	assert.Equal(t, 2, found[0].Line)
}

func TestCheck_WaitViaPairRuleNamesTheMissingKeyword(t *testing.T) {
	t.Parallel()

	require.NoError(t, workflow.CheckVia(true, true))
	require.NoError(t, workflow.CheckVia(false, false))
	require.ErrorContains(t, workflow.CheckVia(true, false), "to needs `via`")
	require.ErrorContains(t, workflow.CheckVia(false, true), "via needs `to`")
}

func TestCheck_WaitViaNumberIsAWholeNumberFromOneToTheLimit(t *testing.T) {
	t.Parallel()

	require.NoError(t, workflow.CheckViaNumber(1))
	require.NoError(t, workflow.CheckViaNumber(1<<31-1))
	require.ErrorContains(t, workflow.CheckViaNumber(0), "via must be the number of a pull request or issue")
	require.ErrorContains(t, workflow.CheckViaNumber(-4), "via must be the number of a pull request or issue")
	require.ErrorContains(t, workflow.CheckViaNumber(1<<31), "via must be the number of a pull request or issue")
}

func TestCheck_WaitViaRefusesAnIntegerThatIsTooBigForTheKeyword(t *testing.T) {
	t.Parallel()

	file := folder(t, map[string]string{"workflow.star": "def main(item):\n    wait(question = \"q\", to = [\"ana\"], via = 99999999999999999999)\n"}, "workflow.star")

	found, unparsed := workflow.FixtureChecker().Check(file)

	require.False(t, unparsed)
	require.NotEmpty(t, found)
	assert.Contains(t, found[0].Text, `for parameter "via"`)
	assert.Contains(t, found[0].Text, "out of range")
}
