package step_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

func builtin(name string) step.Builtin { return step.Builtin{Name: name} }

func TestNewRegistry_RefusesTwoModulesThatNameTheSameBuiltin(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{
		{Name: "land", Builtins: []step.Builtin{builtin("merge")}},
		{Name: "extra", Builtins: []step.Builtin{builtin("merge")}},
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), `module "land" and module "extra" both define the builtin "merge"`)
}

func TestNewRegistry_RefusesOneModuleThatNamesABuiltinTwice(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{{Name: "land", Builtins: []step.Builtin{builtin("merge"), builtin("merge")}}})

	require.Error(t, err)
	assert.Contains(t, err.Error(), `module "land" and module "land" both define the builtin "merge"`)
}

func TestNewRegistry_RefusesTwoModulesThatRecordTheSameStepKind(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{
		{Name: "land", Kinds: []string{"merge"}},
		{Name: "extra", Kinds: []string{"merge"}},
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), `module "land" and module "extra" both record the step kind "merge"`)
}

func TestNewRegistry_ReportsEveryClashAtOnce(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{
		{Name: "a", Builtins: []step.Builtin{builtin("x")}, Kinds: []string{"x"}},
		{Name: "b", Builtins: []step.Builtin{builtin("x")}, Kinds: []string{"x"}},
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "builtin")
	assert.Contains(t, err.Error(), "step kind")
}

func TestRegistry_JoinsTheModulesInSortedOrder(t *testing.T) {
	t.Parallel()

	params := []workflow.Param{{Name: "name", Kind: workflow.KindText}}
	registry, err := step.NewRegistry([]step.Module{
		{Name: "b", Builtins: []step.Builtin{{Name: "zeta", Params: params, Results: []string{"out"}}}, Kinds: []string{"zeta", "alpha"}},
		{Name: "a", Builtins: []step.Builtin{builtin("beta"), {Name: "empty", Params: []workflow.Param{}}}, Kinds: []string{"mid"}},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"beta", "empty", "zeta"}, registry.Names())
	assert.Equal(t, []string{"alpha", "mid", "zeta"}, registry.Kinds())

	found, ok := registry.Builtin("zeta")
	require.True(t, ok)
	assert.Equal(t, "zeta", found.Name)

	_, ok = registry.Builtin("missing")
	assert.False(t, ok)
}

func TestRegistry_KindsReturnsACopy(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{{Name: "a", Kinds: []string{"one"}}})
	require.NoError(t, err)

	registry.Kinds()[0] = "changed"

	assert.Equal(t, []string{"one"}, registry.Kinds())
}

func TestRegistry_RefusesTwoModulesThatOwnOneClass(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{
		{Name: "first", Commands: []step.CommandClass{{Class: "fake"}}},
		{Name: "second", Commands: []step.CommandClass{{Class: "fake"}}},
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), `module "first" and module "second" both own the command class "fake"`)
}

func TestRegistry_RefusesOneModuleThatOwnsAClassTwice(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "fake"}, {Class: "fake"}}}})

	require.ErrorContains(t, err, `module "m" and module "m" both own the command class "fake"`)
}

func TestRegistry_RefusesAClassWithNoName(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Dry: step.DryAnswer{Stdout: "x"}}}}})

	require.ErrorContains(t, err, `module "m" declares a command class with no name`)
}

func TestRegistry_RefusesAModuleThatDeclaresTheDefaultClass(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "default"}}}})

	require.ErrorContains(t, err, `module "m" declares the command class "default", which is reserved`)
}

func TestRegistry_RefusesAModuleThatDeclaresTheGateClass(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "gate"}}}})

	require.ErrorContains(t, err, `module "m" declares the command class "gate", which is reserved`)
}

func TestRegistry_RefusesAClassNameThatNoHostBlockCanHold(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"a_space":              "a b",
		"only_a_space":         " ",
		"a_path":               "../x",
		"a_slash":              "a/b",
		"a_leading_dot":        ".a",
		"a_leading_dash":       "-a",
		"a_leading_underscore": "_a",
		"a_trailing_newline":   "a\n",
		"a_letter_past_z":      "é",
	}

	for name, class := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: class}}}})

			require.ErrorContains(t, err, fmt.Sprintf(`module "m" declares the command class %q. Use letters, digits`, class))
		})
	}
}

func TestRegistry_OwnsAClassWithAPlainNameThatIsNotReserved(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"default_in_another_case": "Default",
		"gate_in_another_case":    "GATE",
		"default_with_a_suffix":   "default-2",
		"gate_with_a_suffix":      "gates",
		"every_allowed_mark":      "a.b_c-1",
		"one_digit":               "9",
	}

	for name, class := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			registry, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: class}}}})
			require.NoError(t, err)

			_, owned := registry.DryAnswer(class)
			assert.True(t, owned)
		})
	}
}

func TestRegistry_ReportsEachModuleThatDeclaresARefusedClass(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{
		{Name: "first", Commands: []step.CommandClass{{Class: "gate"}, {Class: "a b"}}},
		{Name: "second", Commands: []step.CommandClass{{Class: "gate"}}},
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), `module "first" declares the command class "gate"`)
	assert.Contains(t, err.Error(), `module "first" declares the command class "a b"`)
	assert.Contains(t, err.Error(), `module "second" declares the command class "gate"`)
	assert.NotContains(t, err.Error(), "both own", "no module owns a refused class")
}

func TestRegistry_DryAnswerGivesTheAnswerOfTheOwnerOfAClass(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{
		{Name: "a", Commands: []step.CommandClass{{Class: "one", Dry: step.DryAnswer{Stdout: "from-a"}}}},
		{Name: "b", Commands: []step.CommandClass{{Class: "two", Dry: step.DryAnswer{Stdout: "from-b", RC: 2}}}},
	})
	require.NoError(t, err)

	answer, owned := registry.DryAnswer("two")
	require.True(t, owned)
	assert.Equal(t, step.DryAnswer{Stdout: "from-b", RC: 2}, answer, "the answer of the class, not of the first module")

	_, owned = registry.DryAnswer("three")
	assert.False(t, owned, "no module owns the class")

	_, owned = registry.DryAnswer("")
	assert.False(t, owned, "the empty class is never owned")
}

func TestNewRegistry_AnEmptyListIsAnEmptyRegistry(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry(nil)

	require.NoError(t, err)
	assert.Empty(t, registry.Names())
	assert.Empty(t, registry.Kinds())
}

func TestRegistry_TheTableHoldsTheNamesParamsAndResultsOfEachBuiltin(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{{Name: "m", Builtins: []step.Builtin{
		{Name: "polish", Params: []workflow.Param{{Name: "shade", Kind: workflow.KindText}}, Results: []string{"shade"}},
		{Name: "buff"},
	}}})
	require.NoError(t, err)

	table := registry.Table()

	assert.True(t, table.Has("polish"))
	assert.True(t, table.Has("buff"))
	assert.False(t, table.Has("nope"))

	params, signed := table.Signature("polish")
	require.True(t, signed)
	assert.Equal(t, "shade", params[0].Name)

	fields, has := table.ResultFields("polish")
	require.True(t, has)
	assert.Equal(t, []string{"shade"}, fields)

	_, signed = table.Signature("buff")
	assert.False(t, signed, "a builtin that declares no params takes no fixed keywords")
}
