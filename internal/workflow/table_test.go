package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/workflow"
)

// otherModule is a module that this package has never heard of: its builtins have no row in the static tables.
func otherModule() workflow.Table {
	return workflow.NewTable([]workflow.Decl{
		{Name: "polish", Params: []workflow.Param{{Name: "shade", Kind: workflow.KindText, Required: true}, {Name: "coats", Kind: workflow.KindInt}}, Results: []string{"shade", "coats"}},
		{Name: "buff"},
	})
}

func checkWith(t *testing.T, table workflow.Table, text string) []string {
	t.Helper()

	found, _ := workflow.NewChecker(table).Check(folder(t, map[string]string{"workflow.star": text}, "workflow.star"))

	return problems(found)
}

func TestCheck_AcceptsTheNamesOfTheModuleList(t *testing.T) {
	t.Parallel()

	table := otherModule()

	assert.Empty(t, checkWith(t, table, "def main(item):\n    r = polish(shade = \"red\", coats = 2)\n    buff()\n    print(r.shade, r.coats)\n    print(json.encode({}), struct(a = 1))\n"), "the names of the list, json and struct pass")
	assert.NotEmpty(t, checkWith(t, table, "def main(item):\n    command(run = [\"a\"])\n"), "a name of no module in the list is refused")
	assert.NotEmpty(t, checkWith(t, table, "def main(item):\n    polish(shade = \"red\", gloss = 1)\n"), "a keyword that the signature of the module lacks is refused")
	assert.NotEmpty(t, checkWith(t, table, "def main(item):\n    polish(coats = 1)\n"), "a required keyword of the module signature is enforced")
	assert.NotEmpty(t, checkWith(t, table, "def main(item):\n    r = polish(shade = \"red\")\n    print(r.gloss)\n"), "a field that the result of the module lacks is refused")
}

func TestUnpack_ReadsTheParamsOfAModuleBuiltin(t *testing.T) {
	t.Parallel()

	params, ok := otherModule().Signature("polish")
	require.True(t, ok)

	var (
		shade string
		coats int
	)

	kwargs := []starlark.Tuple{{starlark.String("shade"), starlark.String("red")}, {starlark.String("coats"), starlark.MakeInt(3)}}
	require.NoError(t, workflow.Unpack(params, "polish", nil, kwargs, map[string]any{"shade": &shade, "coats": &coats}))
	assert.Equal(t, "red", shade)
	assert.Equal(t, 3, coats)

	err := workflow.Unpack(params, "polish", nil, []starlark.Tuple{{starlark.String("gloss"), starlark.MakeInt(1)}}, map[string]any{"shade": &shade, "coats": &coats})
	require.ErrorContains(t, err, `unexpected keyword argument "gloss"`)

	err = workflow.Unpack(params, "polish", nil, nil, map[string]any{"shade": &shade})
	assert.ErrorContains(t, err, "destinations that differ from the keywords of its signature")
}

func TestTable_HoldsTheNamesSignaturesAndResultFieldsOfItsDecls(t *testing.T) {
	t.Parallel()

	table := otherModule()

	for _, name := range []string{"polish", "buff", "json", "struct"} {
		assert.True(t, table.Has(name), name)
	}

	assert.False(t, table.Has("command"))

	_, signed := table.Signature("buff")
	assert.False(t, signed, "a builtin with no params takes no fixed keywords")

	fields, ok := table.ResultFields("polish")
	require.True(t, ok)
	assert.Equal(t, []string{"shade", "coats"}, fields)

	fields[0] = "changed"
	again, _ := table.ResultFields("polish")
	assert.Equal(t, []string{"shade", "coats"}, again, "the caller gets a copy")

	_, ok = table.ResultFields("buff")
	assert.False(t, ok)
}
