package step_test

import (
	"bytes"
	"encoding/json"
	"errors"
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

func TestRegistry_RefusesAReservedClass(t *testing.T) {
	t.Parallel()

	for _, class := range []string{"default", "gate"} {
		_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: class}}}})

		require.ErrorContains(t, err, `module "m" declares the command class "`+class+`", which is reserved`)
	}
}

func TestRegistry_RefusesAClassThatTheSlotPatternRefuses(t *testing.T) {
	t.Parallel()

	for _, class := range []string{"-lead", "has space", "a/b", ".dot"} {
		_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: class}}}})

		require.ErrorContains(t, err, `module "m" declares the command class "`+class+`". Use letters, digits`)
	}
}

func TestRegistry_AcceptsAClassWithDotsDashesAndUnderscores(t *testing.T) {
	t.Parallel()

	_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "a.b-c_d9"}}}})

	require.NoError(t, err)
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

func okLine() *step.Line {
	return &step.Line{
		Fields: []step.FieldSpec{{Name: "hits", Kind: step.KindInt}, {Name: "note", Kind: step.KindText}},
		Read: func(step.CommandRecord) ([]step.Field, error) {
			return []step.Field{{Name: "hits", Value: step.Int(0)}, {Name: "note", Value: step.Text("a\"b")}}, nil
		},
	}
}

func TestFields_EncodeAsOneObjectInTheDeclaredOrder(t *testing.T) {
	t.Parallel()

	out, err := json.Marshal(step.Fields{{Name: "zeta", Value: step.Int(0)}, {Name: "alpha", Value: step.Text("a\"b")}, {Name: "mid", Value: step.Bool(false)}})

	require.NoError(t, err)
	assert.JSONEq(t, `{"zeta":0,"alpha":"a\"b","mid":false}`, string(out), "a zero stays a number")
	assert.Equal(t, []string{"zeta", "alpha", "mid"}, keyOrder(t, out), "the order is the declared order, not the sorted order")
}

// keyOrder lists the keys of a JSON object in the order of its text.
func keyOrder(t *testing.T, object []byte) []string {
	t.Helper()

	decoder := json.NewDecoder(bytes.NewReader(object))
	_, err := decoder.Token()
	require.NoError(t, err)

	var keys []string

	for decoder.More() {
		key, err := decoder.Token()
		require.NoError(t, err)

		name, isText := key.(string)
		require.True(t, isText)

		keys = append(keys, name)

		var value json.RawMessage
		require.NoError(t, decoder.Decode(&value))
	}

	return keys
}

func TestValue_PrintsItsKindAsText(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "7", step.Int(7).String())
	assert.Equal(t, "true", step.Bool(true).String())
	assert.Equal(t, "x y", step.Text("x y").String())
	assert.Equal(t, step.KindBool, step.Bool(true).Kind())
	assert.Equal(t, step.FieldKind(0), step.Value{}.Kind(), "a zero value has no kind")
	assert.Empty(t, step.Value{}.String())

	out, err := json.Marshal(step.Fields{{Name: "x"}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"x":""}`, string(out), "a zero value encodes as an empty text")
}

func TestNewRegistry_RefusesALineNoStepCanUse(t *testing.T) {
	t.Parallel()

	read := func(step.CommandRecord) ([]step.Field, error) { return nil, nil }
	lines := []*step.Line{
		{Fields: []step.FieldSpec{{Name: "a", Kind: step.KindInt}}},
		{Read: read},
		{Fields: []step.FieldSpec{{Kind: step.KindInt}}, Read: read},
		{Fields: []step.FieldSpec{{Name: "a"}}, Read: read},
		{Fields: []step.FieldSpec{{Name: "a", Kind: step.KindBool + 1}}, Read: read},
		{Fields: []step.FieldSpec{{Name: "a", Kind: step.KindInt}, {Name: "a", Kind: step.KindText}}, Read: read},
		{Fields: []step.FieldSpec{{Name: "exit_code", Kind: step.KindInt}}, Read: read},
	}

	for at, line := range lines {
		_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "c", Line: line}}}})

		require.Error(t, err, at)
		assert.Contains(t, err.Error(), `module "m" command class "c"`, at)
	}
}

func TestRegistry_GivesTheLineOfAnOwnedClassThatHasOne(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "counted", Line: okLine()}, {Class: "plain"}}}})
	require.NoError(t, err)

	line, ok := registry.Line("counted")
	require.True(t, ok)
	assert.Equal(t, "hits", line.Fields[0].Name)

	_, ok = registry.Line("plain")
	assert.False(t, ok, "a class with no line")

	_, ok = registry.Line("nobody")
	assert.False(t, ok, "a class that no module owns")
}

func TestLine_DecodeGivesTheFieldsThatMatchTheDeclaration(t *testing.T) {
	t.Parallel()

	line := *okLine()
	got, err := line.Decode(step.CommandRecord{})

	require.NoError(t, err)
	assert.Len(t, got, 2)

	none := line
	none.Read = func(step.CommandRecord) ([]step.Field, error) { return nil, nil }
	empty, err := none.Decode(step.CommandRecord{})

	require.NoError(t, err)
	assert.Nil(t, empty, "no field is not an error")
}

func TestLine_DecodeRefusesFieldsThatDoNotMatchTheDeclaration(t *testing.T) {
	t.Parallel()

	hits, note := step.Field{Name: "hits", Value: step.Int(1)}, step.Field{Name: "note", Value: step.Text("")}
	results := [][]step.Field{{hits}, {note, hits}, {{Name: "hits", Value: step.Text("1")}, note}}

	for at, result := range results {
		bad := *okLine()
		bad.Read = func(step.CommandRecord) ([]step.Field, error) { return result, nil }
		_, err := bad.Decode(step.CommandRecord{})

		require.Error(t, err, at)
	}
}

func TestLine_DecodeRefusesAnOutputThatReadRefuses(t *testing.T) {
	t.Parallel()

	refused := *okLine()
	refused.Read = func(step.CommandRecord) ([]step.Field, error) { return nil, errors.New("no") }
	_, err := refused.Decode(step.CommandRecord{})

	require.Error(t, err)
}

func TestNewRegistry_RefusesEveryNameOfTheCoreStepLine(t *testing.T) {
	t.Parallel()

	read := func(step.CommandRecord) ([]step.Field, error) { return nil, nil }

	for _, name := range step.CoreNames() {
		line := &step.Line{Fields: []step.FieldSpec{{Name: name, Kind: step.KindInt}}, Read: read}
		_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "c", Line: line}}}})

		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "core step line", name)
	}

	assert.NotContains(t, step.CoreNames(), "applied", "the engine prints no count of its own: a module may name its field applied")
}

func TestNewRegistry_RefusesAFieldNameThatBreaksTheStatusLine(t *testing.T) {
	t.Parallel()

	read := func(step.CommandRecord) ([]step.Field, error) { return nil, nil }

	for _, name := range []string{"two words", "a=b", "Upper", "tab\t", "digit1", "dash-ed"} {
		line := &step.Line{Fields: []step.FieldSpec{{Name: name, Kind: step.KindInt}}, Read: read}
		_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "c", Line: line}}}})

		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "lower case letters and underscores", name)
	}

	ok := &step.Line{Fields: []step.FieldSpec{{Name: "timed_out_runs", Kind: step.KindInt}}, Read: read}
	_, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "c", Line: ok}}}})
	require.NoError(t, err, "a word name with underscores is the form of the core names")
}

func TestLine_DecodeRefusesTwoFieldsOfOneKindInTheWrongOrder(t *testing.T) {
	t.Parallel()

	line := step.Line{
		Fields: []step.FieldSpec{{Name: "first", Kind: step.KindInt}, {Name: "second", Kind: step.KindInt}},
		Read: func(step.CommandRecord) ([]step.Field, error) {
			return []step.Field{{Name: "second", Value: step.Int(2)}, {Name: "first", Value: step.Int(1)}}, nil
		},
	}

	_, err := line.Decode(step.CommandRecord{})

	require.ErrorContains(t, err, `field 1 is "second" and the line declares "first"`)
}
