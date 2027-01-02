package stubgen_test

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	starjson "go.starlark.net/lib/json"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/stubgen"
	"github.com/tobocop2/beehest/internal/workflow"
)

func moduleOf(builtins ...step.Builtin) []step.Module {
	return []step.Module{{Name: "test", Builtins: builtins}}
}

func builtinsText(t *testing.T, modules []step.Module) string {
	t.Helper()

	files, err := stubgen.Render(modules)
	require.NoError(t, err)

	return files[0].Text
}

func TestRender_WritesATypedDefInTheDeclaredOrderAndADocstringOfTheKeywordDocs(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{
		Name: "ask", Doc: "Ask a question.",
		Params: []workflow.Param{
			{Name: "text", Kind: workflow.KindText, Required: true, Doc: "the question."},
			{Name: "tries", Kind: workflow.KindInt, Default: "3", Doc: "the number of tries."},
			{Name: "extra", Kind: workflow.KindAny},
			{Name: "flag", Kind: workflow.KindBool},
			{Name: "items", Kind: workflow.KindList},
			{Name: "data", Kind: workflow.KindDict},
		},
	}))

	assert.Equal(t, `def ask(*, text: str, tries: int = 3, extra=None, flag: bool = None, items: list = None, data: dict = None) -> dict:
    """Ask a question.

    Args:
        text: the question.
        tries: the number of tries.
    """
    pass
`, got)
}

func TestRender_PutsTheBareStarAfterTheKeywordsThatTakeAPositionInDeclaredOrder(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{
		Name: "ask", Doc: "Ask a question.",
		Params: []workflow.Param{
			{Name: "first", Kind: workflow.KindText, Required: true, Positional: true},
			{Name: "tries", Kind: workflow.KindInt, Default: "3", Doc: "the number of tries.", Positional: true},
			{Name: "gate", Kind: workflow.KindAny, Required: true, Doc: "the gate."},
			{Name: "extra", Kind: workflow.KindAny},
			{Name: "last", Kind: workflow.KindText, Required: true},
		},
	}))

	assert.Equal(t, `def ask(first: str, tries: int = 3, *, gate, extra=None, last: str) -> dict:
    """Ask a question.

    Args:
        tries: the number of tries.
        gate: the gate.
    """
    pass
`, got)
}

func TestRender_GivesABuiltinWithADocAndNoKeywordDocAOneLineDocstring(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{Name: "now", Doc: "Return the time.", Params: []workflow.Param{}}))

	assert.Equal(t, "def now() -> dict:\n    \"\"\"Return the time.\"\"\"\n    pass\n", got)
}

func TestRender_GivesABuiltinWithNoDocNoDocstringAndNoKeywordDocLine(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{Name: "quiet", Params: []workflow.Param{{Name: "a", Kind: workflow.KindText, Doc: "text."}}}))

	assert.Equal(t, "def quiet(*, a: str = None) -> dict:\n    pass\n", got)
}

func TestRender_GivesABuiltinWithNoFixedKeywordsAnyKeyword(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{Name: "make"}))

	assert.Equal(t, "def make(**kwargs) -> dict:\n    pass\n", got)
}

func TestRender_SortsTheBuiltinsByNameAndSeparatesThemWithTwoBlankLines(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{Name: "b", Params: []workflow.Param{}}, step.Builtin{Name: "a", Params: []workflow.Param{}}))

	assert.Equal(t, "def a() -> dict:\n    pass\n\n\ndef b() -> dict:\n    pass\n", got)
}

func TestRender_GivesABuiltinWithResultFieldsAClassOfThoseFieldsAndReturnsIt(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{Name: "pr_state", Doc: "Read the state.", Params: []workflow.Param{}, Results: []string{"state", "found"}}))

	assert.Equal(t, `class PrStateResult:
    """The fields of the result of pr_state."""

    state = None
    found = None


def pr_state() -> PrStateResult:
    """Read the state."""
    pass
`, got)
}

func TestRender_NamesTheClassOfABuiltinWithEmptyWordsInItsNameWithoutFailing(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{Name: "a__b_", Params: []workflow.Param{}, Results: []string{"x"}}))

	assert.Contains(t, got, "class ABResult:\n")
	assert.Contains(t, got, "def a__b_() -> ABResult:")
}

func TestRender_RefusesTwoBuiltinsWithResultFieldsThatGiveOneClassName(t *testing.T) {
	t.Parallel()

	_, err := stubgen.Render(moduleOf(
		step.Builtin{Name: "a_b", Params: []workflow.Param{}, Results: []string{"x"}},
		step.Builtin{Name: "a__b", Params: []workflow.Param{}, Results: []string{"y"}},
	))

	require.Error(t, err)
	assert.Contains(t, err.Error(), `"a__b" and "a_b" both give the result class "ABResult"`)
}

func TestRender_RefusesAKeywordNamedTrueFalseOrNone(t *testing.T) {
	t.Parallel()

	for _, keyword := range []string{"True", "False", "None"} {
		t.Run(keyword, func(t *testing.T) {
			t.Parallel()

			_, err := stubgen.Render(moduleOf(step.Builtin{Name: "go", Params: []workflow.Param{{Name: "ok"}, {Name: keyword}}}))

			require.Error(t, err)
			assert.Contains(t, err.Error(), `the builtin "go" has a keyword named "`+keyword+`", which Python reserves`)
		})
	}
}

func TestRender_RefusesAResultFieldNamedTrueFalseOrNone(t *testing.T) {
	t.Parallel()

	for _, field := range []string{"True", "False", "None"} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()

			_, err := stubgen.Render(moduleOf(step.Builtin{Name: "go", Params: []workflow.Param{}, Results: []string{"ok", field}}))

			require.Error(t, err)
			assert.Contains(t, err.Error(), `the builtin "go" has a result field named "`+field+`", which Python reserves`)
		})
	}
}

func TestRender_AllowsAResultFieldWhoseNameOnlyContainsTrueFalseOrNone(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{Name: "go", Params: []workflow.Param{}, Results: []string{"true", "none", "None_of"}}))

	assert.Contains(t, got, "    true = None\n    none = None\n    None_of = None\n")
}

func TestRender_AllowsAKeywordWhoseNameOnlyContainsTrueFalseOrNone(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{Name: "go", Params: []workflow.Param{{Name: "true"}, {Name: "none"}, {Name: "None_of"}}}))

	assert.Contains(t, got, "def go(*, true=None, none=None, None_of=None) -> dict:")
}

func TestRender_AllowsTwoBuiltinsThatGiveOneClassNameWhenOnlyOneHasResultFields(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(
		step.Builtin{Name: "a_b", Params: []workflow.Param{}, Results: []string{"x"}},
		step.Builtin{Name: "a__b", Params: []workflow.Param{}},
	))

	assert.Equal(t, 1, strings.Count(got, "class ABResult:"))
}

func TestRender_WritesAFieldTheRegistryGainsIntoTheClass(t *testing.T) {
	t.Parallel()

	before := builtinsText(t, moduleOf(step.Builtin{Name: "now", Params: []workflow.Param{}, Results: []string{"slept"}}))
	after := builtinsText(t, moduleOf(step.Builtin{Name: "now", Params: []workflow.Param{}, Results: []string{"slept", "extra"}}))

	assert.NotContains(t, before, "extra = None")
	assert.Contains(t, after, "    extra = None\n")
}

func TestRender_GivesABuiltinWithNoResultFieldsNoClassAndDict(t *testing.T) {
	t.Parallel()

	got := builtinsText(t, moduleOf(step.Builtin{Name: "env", Params: []workflow.Param{}}, step.Builtin{Name: "none", Params: []workflow.Param{}, Results: []string{}}))

	assert.NotContains(t, got, "class ")
	assert.Contains(t, got, "def env() -> dict:")
	assert.Contains(t, got, "def none() -> dict:")
}

func TestRender_RefusesTwoModulesThatNameOneBuiltin(t *testing.T) {
	t.Parallel()

	_, err := stubgen.Render([]step.Module{{Name: "one", Builtins: []step.Builtin{{Name: "x"}}}, {Name: "two", Builtins: []step.Builtin{{Name: "x"}}}})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "the step modules are invalid")
}

func TestRender_TheJSONStubHoldsExactlyTheFunctionsOfTheStarlarkJSONModule(t *testing.T) {
	t.Parallel()

	files, err := stubgen.Render(moduleOf())
	require.NoError(t, err)
	require.Equal(t, stubgen.JSONFile, files[1].Path)

	var defined []string
	for _, match := range regexp.MustCompile(`(?m)^def (\w+)\(`).FindAllStringSubmatch(files[1].Text, -1) {
		defined = append(defined, match[1])
	}

	assert.Equal(t, slices.Sorted(maps.Keys(starjson.Module.Members)), slices.Sorted(slices.Values(defined)))
}

// stubSignature is the parameters of a def of a stub: the names before the bare star, how many of them are required, and the names that have a default.
type stubSignature struct {
	positional, optional []string
	required             int
	keywordOnly          bool
}

// signatureOf reads the def of a function from the text of a stub.
func signatureOf(t *testing.T, text, name string) stubSignature {
	t.Helper()

	match := regexp.MustCompile(`(?m)^def ` + name + `\((.*)\)(?: -> \w+)?:$`).FindStringSubmatch(text)
	require.NotNil(t, match, "the stub has no def of %s", name)

	var sig stubSignature

	for _, param := range strings.Split(match[1], ", ") {
		if param == "*" {
			sig.keywordOnly = true

			continue
		}

		keyword := strings.FieldsFunc(param, func(r rune) bool { return r == ':' || r == '=' || r == ' ' })[0]

		if !sig.keywordOnly {
			sig.positional = append(sig.positional, keyword)
		}

		if strings.Contains(param, "=") {
			sig.optional = append(sig.optional, keyword)
		} else if !sig.keywordOnly {
			sig.required++
		}
	}

	return sig
}

func TestRender_EachJSONStubDefBindsItsArgumentsLikeTheStarlarkFunction(t *testing.T) {
	t.Parallel()

	files, err := stubgen.Render(moduleOf())
	require.NoError(t, err)

	thread := &starlark.Thread{Name: "json-stub"}
	call := func(name string, positional int, keyword string) error {
		args := make(starlark.Tuple, positional)
		for i := range args {
			args[i] = starlark.String("1")
		}

		var kwargs []starlark.Tuple
		if keyword != "" {
			kwargs = append(kwargs, starlark.Tuple{starlark.String(keyword), starlark.String(" ")})
		}

		_, callErr := starlark.Call(thread, starjson.Module.Members[name], args, kwargs)

		return callErr
	}

	for _, name := range slices.Sorted(maps.Keys(starjson.Module.Members)) {
		sig := signatureOf(t, files[1].Text, name)

		require.NoError(t, call(name, sig.required, ""), "%s takes the required positional parameters alone", name)
		require.NoError(t, call(name, len(sig.positional), ""), "%s takes every positional parameter that the stub declares", name)
		require.Error(t, call(name, len(sig.positional)+1, ""), "%s takes no positional parameter beyond the stub", name)
		require.Positive(t, sig.required, "%s has a required positional parameter", name)
		require.Error(t, call(name, sig.required-1, ""), "%s needs its required positional parameters", name)

		for _, keyword := range sig.optional {
			assert.NoError(t, call(name, sig.required, keyword), "%s.%s binds by keyword", name, keyword)
		}
	}
}

func TestWrite_WritesEachFileUnderTheFolderAndMakesTheSubfolder(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "stubs")

	require.NoError(t, stubgen.Write(dir, []stubgen.File{{Path: "a.py", Text: "one"}, {Path: "json/__init__.py", Text: "two"}}))

	one, err := os.ReadFile(filepath.Join(dir, "a.py")) //nolint:gosec // a test reads a file below its own temporary folder
	require.NoError(t, err)
	two, err := os.ReadFile(filepath.Join(dir, "json", "__init__.py")) //nolint:gosec // a test reads a file below its own temporary folder
	require.NoError(t, err)
	assert.Equal(t, "one", string(one))
	assert.Equal(t, "two", string(two))
}

func TestWrite_GivesTheFilesTheMode0600AndTheFoldersTheMode0750(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "stubs")

	require.NoError(t, stubgen.Write(dir, []stubgen.File{{Path: "json/__init__.py", Text: "x"}}))

	file, err := os.Stat(filepath.Join(dir, "json", "__init__.py"))
	require.NoError(t, err)
	folder, err := os.Stat(filepath.Join(dir, "json"))
	require.NoError(t, err)

	assert.Equal(t, os.FileMode(0o600), file.Mode().Perm())
	assert.Equal(t, os.FileMode(0o750), folder.Mode().Perm())
}

func TestWrite_FailsWhenAFileStandsWhereTheFolderBelongs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	blocker := filepath.Join(dir, "json")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))

	err := stubgen.Write(dir, []stubgen.File{{Path: "json/__init__.py", Text: "x"}})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "make the folder of")
}

func TestWrite_FailsWhenAFolderStandsWhereTheFileBelongs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "a.py"), 0o750))

	err := stubgen.Write(dir, []stubgen.File{{Path: "a.py", Text: "x"}})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "write ")
}

func syncModules() []step.Module { return moduleOf(step.Builtin{Name: "ask", Doc: "Ask a question."}) }

func readFile(t *testing.T, path string) string {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // a test reads a file below its own temporary folder
	require.NoError(t, err)

	return string(text)
}

func TestSync_WritesEveryFileIntoAnEmptyFolder(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), stubgen.FolderName)
	want, err := stubgen.Render(syncModules())
	require.NoError(t, err)

	written, err := stubgen.Sync(dir, syncModules())

	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(dir, stubgen.BuiltinsFile), filepath.Join(dir, filepath.FromSlash(stubgen.JSONFile))}, written)

	for _, file := range want {
		assert.Equal(t, file.Text, readFile(t, filepath.Join(dir, filepath.FromSlash(file.Path))))
	}
}

func TestSync_ReplacesAFileThatDiffers(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	_, err := stubgen.Sync(dir, syncModules())
	require.NoError(t, err)

	builtins := filepath.Join(dir, stubgen.BuiltinsFile)
	jsonStub := filepath.Join(dir, filepath.FromSlash(stubgen.JSONFile))
	keep := readFile(t, jsonStub)
	require.NoError(t, os.WriteFile(builtins, []byte("old"), 0o600))

	written, err := stubgen.Sync(dir, syncModules())

	require.NoError(t, err)
	assert.Equal(t, []string{builtins}, written, "only the file that differs is written")
	assert.Equal(t, builtinsText(t, syncModules()), readFile(t, builtins))
	assert.Equal(t, keep, readFile(t, jsonStub))
}

func TestSync_WritesNothingWhenTheFolderIsUpToDate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	_, err := stubgen.Sync(dir, syncModules())
	require.NoError(t, err)

	before, err := os.Stat(filepath.Join(dir, stubgen.BuiltinsFile))
	require.NoError(t, err)

	written, err := stubgen.Sync(dir, syncModules())

	require.NoError(t, err)
	assert.Empty(t, written)

	after, err := os.Stat(filepath.Join(dir, stubgen.BuiltinsFile))
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "an up to date file is not swapped for a new one")
}

func TestSync_FailsForModulesThatClash(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	clash := []step.Module{{Name: "a", Builtins: []step.Builtin{{Name: "ask"}}}, {Name: "b", Builtins: []step.Builtin{{Name: "ask"}}}}

	written, err := stubgen.Sync(dir, clash)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "the step modules are invalid")
	assert.Empty(t, written)
	assert.NoFileExists(t, filepath.Join(dir, stubgen.BuiltinsFile))
}

func TestSync_FailsWhenAStubCannotBeRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, stubgen.BuiltinsFile), 0o750))

	written, err := stubgen.Sync(dir, syncModules())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "read ")
	assert.Empty(t, written)
}

func TestSync_FailsWhenTheFolderCannotBeMade(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.Symlink(filepath.Join(dir, "missing", "target"), filepath.Join(dir, "json")))

	written, err := stubgen.Sync(dir, syncModules())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "make the folder of")
	assert.Equal(t, []string{filepath.Join(dir, stubgen.BuiltinsFile)}, written, "the file that was written before the failure is named")
}
