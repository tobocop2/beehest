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
		step.Builtin{Name: "zeta", Group: "Second", Doc: "Do a thing. It has a|b and <c>.", NeedsRepository: true, Results: []string{"ok"}, Params: []workflow.Param{
			{Name: "need", Kind: workflow.KindText, Required: true, Doc: "the need."},
			{Name: "tries", Kind: workflow.KindInt, Default: "3"},
		}},
		step.Builtin{Name: "beta", Group: "First", Doc: "Take anything"},
		step.Builtin{Name: "alpha", Group: "Second", Doc: "Take nothing.", Params: []workflow.Param{}},
	))
	require.NoError(t, err)

	assert.Equal(t, "<details>\n<summary>All 3 building blocks</summary>\n\n"+
		"For the arguments and the results, see [building blocks](docs/building-blocks.md). For workflows that use them, see the [examples](examples). "+
		"\"Yes\" in the Repo column means that beehest refuses the block in a project with no repository.\n\n"+
		"**Second**\n\n| Block | What it does | Repo |\n|---|---|---|\n| `zeta` | Do a thing. | Yes |\n| `alpha` | Take nothing. |  |\n\n"+
		"**First**\n\n| Block | What it does | Repo |\n|---|---|---|\n| `beta` | Take anything |  |\n\n"+
		"</details>\n", readme)

	assert.Contains(t, page, "- Second: [`zeta`](#zeta), [`alpha`](#alpha)\n- First: [`beta`](#beta)\n")
	assert.Contains(t, page, "### zeta\n\nDo a thing. It has a\\|b and &lt;c>.\n\n```starlark\nzeta(need)\n```\n")
	assert.Contains(t, page, "| `need` | text | Yes |  | the need. |\n| `tries` | int |  | `3` |  |\n")
	assert.Contains(t, page, "Returns: `ok`.\n\nNeeds a repository.\n")
	assert.Contains(t, page, "```starlark\nbeta(...)\n```\n")
	assert.Contains(t, page, "```starlark\nalpha()\n```\n")
}

func TestBlocks_RefusesABuiltinWithNoGroup(t *testing.T) {
	t.Parallel()

	_, _, err := stubgen.Blocks(moduleOf(step.Builtin{Name: "stray"}))

	require.EqualError(t, err, `the builtin "stray" has no group. Give it one where module "test" declares it`)
}

func TestBlocks_RefusesInvalidModules(t *testing.T) {
	t.Parallel()

	_, _, err := stubgen.Blocks(moduleOf(step.Builtin{Name: "twice", Group: "G"}, step.Builtin{Name: "twice", Group: "G"}))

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
