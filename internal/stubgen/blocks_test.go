package stubgen_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/stubgen"
	"github.com/tobocop2/beehest/internal/workflow"
)

func TestBlocks_ListsTheGroupsAndTheBuiltinsInTheDeclaredOrder(t *testing.T) {
	t.Parallel()

	readme, page, err := stubgen.Blocks(moduleOf(
		step.Builtin{Name: "zeta", Group: "Second", Summary: "Do a thing.", ExemptKeyword: "need", Doc: "Do a thing. It has a|b and <c>.", NeedsRepository: true, Results: []string{"ok"}, Params: []workflow.Param{
			{Name: "need", Kind: workflow.KindText, Required: true, Doc: "the need.", Positional: true},
			{Name: "tries", Kind: workflow.KindInt, Default: "3"},
			{Name: "must", Kind: workflow.KindText, Required: true},
		}},
		step.Builtin{Name: "beta", Group: "First", Summary: "Take anything.", Doc: "Take anything", NeedsForge: true, NeedsRepository: true},
		step.Builtin{Name: "gamma", Group: "First", Summary: "Do nothing.", Params: []workflow.Param{}},
		step.Builtin{Name: "alpha", Group: "Second", Summary: "Take nothing.", NeedsRepository: true, Doc: "Take nothing.", Params: []workflow.Param{}},
	))
	require.NoError(t, err)

	assert.Equal(t, "<details>\n<summary>All 4 building blocks</summary>\n\n"+
		"For the arguments and the results, see [building blocks](docs/building-blocks.md). For workflows that use them, see the [examples](examples). "+
		"The Needs column says what a project must have for the block. An empty cell means neither a repository nor a forge.\n\n"+
		"**Second**\n\n| Block | What it does | Needs |\n|---|---|---|\n| `zeta` | Do a thing. | a repository, unless `need` is given |\n| `alpha` | Take nothing. | a repository |\n\n"+
		"**First**\n\n| Block | What it does | Needs |\n|---|---|---|\n| `beta` | Take anything. | a forge |\n| `gamma` | Do nothing. |  |\n\n"+
		"</details>\n", readme)

	assert.Contains(t, page, "- Second: [`zeta`](#zeta), [`alpha`](#alpha)\n- First: [`beta`](#beta), [`gamma`](#gamma)\n")
	assert.Contains(t, page, "### zeta\n\nDo a thing. It has a\\|b and &lt;c>.\n\n```starlark\nzeta(need, must = must)\n```\n")
	assert.Contains(t, page, "| `need` | text | Yes |  | the need. |\n| `tries` | int |  | `3` |  |\n")
	assert.Contains(t, page, "Returns: `ok`.\n\nNeeds a repository, unless `need` is given.\n")
	assert.Contains(t, page, "```starlark\nbeta(...)\n```\n")
	assert.Contains(t, page, "```starlark\nalpha()\n```\n")
}

func TestBlocks_RefusesABuiltinWithNoGroupOrNoSummary(t *testing.T) {
	t.Parallel()

	_, _, err := stubgen.Blocks(moduleOf(step.Builtin{Name: "stray", Group: "G"}))

	require.EqualError(t, err, `the builtin "stray" has no group or no summary. Give it both where module "test" declares it`)
}

func TestBlocks_RefusesALineThatNamesNoBuiltinAndNamesTheLine(t *testing.T) {
	t.Parallel()

	modules := moduleOf(step.Builtin{Name: "alpha", Group: "G", Summary: "Do alpha."})
	modules[0].StaleLines = []string{"gone forge: Do what was removed."}

	_, _, err := stubgen.Blocks(modules)

	require.EqualError(t, err, `module "test" has a line for no builtin of its own: ["gone forge: Do what was removed."]. Remove the line, or give it the name of a builtin`)
}

func TestBlocks_RefusesInvalidModules(t *testing.T) {
	t.Parallel()

	_, _, err := stubgen.Blocks(moduleOf(step.Builtin{Name: "twice"}, step.Builtin{Name: "twice"}))

	require.ErrorContains(t, err, "the step modules are invalid")
}

func TestSplice_ReplacesOnlyTheTextBetweenTheMarkers(t *testing.T) {
	t.Parallel()

	const begin, end = "<!-- blocks:begin, written by make docs-blocks -->\n", "<!-- blocks:end -->\n"

	got, err := stubgen.Splice("head\n"+begin+"old\n"+end+"tail\n", "new\n")

	require.NoError(t, err)
	assert.Equal(t, "head\n"+begin+"new\n"+end+"tail\n", got)

	for _, broken := range []string{"no markers", begin + "no end", end + begin} {
		_, err = stubgen.Splice(broken, "new\n")
		require.ErrorContains(t, err, "the document needs the line", broken)
	}
}
