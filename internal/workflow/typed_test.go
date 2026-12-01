package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/workflow"
)

// schemaDict makes the Starlark dict of a one-key schema, such as {"type": "integer"}.
func schemaDict(t *testing.T, key string, value starlark.Value) *starlark.Dict {
	t.Helper()

	return outputsOf(t, starlark.String(key), value)
}

// outputsOf makes a dict from pairs of keys and values.
func outputsOf(t *testing.T, entries ...starlark.Value) *starlark.Dict {
	t.Helper()

	dict := starlark.NewDict(len(entries) / 2)

	for i := 0; i+1 < len(entries); i += 2 {
		require.NoError(t, dict.SetKey(entries[i], entries[i+1]))
	}

	return dict
}

func TestOutputs_ReadsAListOfNamesAsTextAndADictAsTypedOutputs(t *testing.T) {
	t.Parallel()

	declared, err := workflow.Outputs(starlark.NewList([]starlark.Value{starlark.String("a"), starlark.String("b")}))
	require.NoError(t, err)
	require.Len(t, declared, 2)
	assert.Equal(t, "a", declared[0].Name)
	assert.Nil(t, declared[0].Schema)

	declared, err = workflow.Outputs(outputsOf(t,
		starlark.String("count"), schemaDict(t, "type", starlark.String("integer")),
		starlark.String("tag"), schemaDict(t, "enum", starlark.NewList([]starlark.Value{starlark.String("a")})),
	))
	require.NoError(t, err)
	require.Len(t, declared, 2)
	assert.Equal(t, "count", declared[0].Name)
	assert.JSONEq(t, `{"type":"integer"}`, string(declared[0].Schema.JSON()))
	assert.Equal(t, "tag", declared[1].Name)

	for _, none := range []starlark.Value{nil, starlark.None} {
		declared, err = workflow.Outputs(none)
		require.NoError(t, err)
		assert.Empty(t, declared)
	}
}

func TestOutputs_RefusesWhatIsNeitherAListOfNamesNorADictOfSchemas(t *testing.T) {
	t.Parallel()

	count := starlark.String("count")

	for name, test := range map[string]struct {
		value starlark.Value
		want  string
	}{
		"text":                   {starlark.String("verdict"), "outputs must be a list of strings"},
		"a number in a list":     {starlark.NewList([]starlark.Value{starlark.MakeInt(1)}), "outputs"},
		"a schema that is text":  {outputsOf(t, count, starlark.String("integer")), `outputs "count" must be a JSON Schema dict`},
		"a key that is a number": {outputsOf(t, starlark.MakeInt(1), schemaDict(t, "type", starlark.String("integer"))), "outputs must name each output with a string"},
		"an unknown type":        {outputsOf(t, count, schemaDict(t, "type", starlark.String("nonsense"))), `outputs "count": `},
		"a schema with no JSON":  {outputsOf(t, count, schemaDict(t, "type", starlark.NewBuiltin("f", nil))), `outputs "count": `},
		"a reference outside":    {outputsOf(t, count, schemaDict(t, "$ref", starlark.String("http://127.0.0.1:9/x.json"))), "a $ref may only name this schema"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := workflow.Outputs(test.value)

			require.ErrorContains(t, err, test.want)
		})
	}
}

func TestWaitSchema_ReadsADictAndRefusesAnythingElse(t *testing.T) {
	t.Parallel()

	for _, none := range []starlark.Value{nil, starlark.None} {
		text, err := workflow.WaitSchema(none)
		require.NoError(t, err)
		assert.Empty(t, text)
	}

	text, err := workflow.WaitSchema(schemaDict(t, "type", starlark.String("integer")))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"integer"}`, string(text))

	_, err = workflow.WaitSchema(starlark.String("integer"))
	require.ErrorContains(t, err, "schema must be a JSON Schema dict")

	_, err = workflow.WaitSchema(schemaDict(t, "type", starlark.String("nonsense")))
	require.ErrorContains(t, err, "schema: ")
}

func TestCheck_ReadsADictOfOutputsAndAWaitSchema(t *testing.T) {
	t.Parallel()

	body := "    r = agent(prompt = \"p\", model = \"m\", outputs = {\"count\": {\"type\": \"integer\"}, \"tag\": {\"type\": \"string\"}})\n    x = r.count\n    y = r.tag\n" +
		"    wait(name = \"w\", question = \"q\", schema = {\"type\": \"integer\"})\n"

	assert.Empty(t, checkText(t, "def main(item):\n"+body))
}

func TestCheck_ADictOfOutputsNamesItsFields(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    r = agent(prompt = \"p\", model = \"m\", outputs = {\"count\": {\"type\": \"integer\"}})\n    x = r.other\n")

	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "other")

	got = checkText(t, "def main(item):\n    r = agent(prompt = \"p\", model = \"m\", outputs = ({\"count\": {\"type\": \"integer\"}}))\n    x = r.count\n")
	assert.Empty(t, got)

	got = checkText(t, "def main(item):\n    r = agent(prompt = \"p\", model = \"m\", outputs = {1: {\"type\": \"integer\"}})\n    x = r.other\n")
	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "outputs must name each output with a string")
}

func TestCheck_RefusesASchemaThatDoesNotCompileOrLeavesTheSchema(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ call, want string }{
		"output of an unknown type": {`agent(prompt = "p", model = "m", outputs = {"count": {"type": "nonsense"}})`, `outputs "count": `},
		"output that is text":       {`agent(prompt = "p", model = "m", outputs = {"count": "integer"})`, `outputs "count" must be a JSON Schema dict`},
		"output with a remote ref":  {`agent(prompt = "p", model = "m", outputs = {"count": {"$ref": "http://127.0.0.1:9/x.json"}})`, "a $ref may only name this schema"},
		"output with a file ref":    {`agent(prompt = "p", model = "m", outputs = {"count": {"$ref": "file:///etc/passwd"}})`, "a $ref may only name this schema"},
		"wait of an unknown type":   {`wait(name = "w", schema = {"type": "nonsense"})`, "schema: "},
		"wait that is text":         {`wait(name = "w", schema = "integer")`, "schema must be a JSON Schema dict"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := checkText(t, "def main(item):\n    "+test.call+"\n")

			require.NotEmpty(t, got)
			assert.Contains(t, got[0], test.want)
		})
	}

	assert.Empty(t, checkText(t, "def main(item):\n    agent(prompt = \"p\", model = \"m\", outputs = {\"o\": {\"$defs\": {\"n\": {\"type\": \"integer\"}}, \"type\": \"object\", \"properties\": {\"a\": {\"$ref\": \"#/$defs/n\"}}}})\n"))
}

func TestOutputs_RefusesAKeywordThatNoVocabularyDefines(t *testing.T) {
	t.Parallel()

	typo := outputsOf(t, starlark.String("type"), starlark.String("integer"), starlark.String("minimun"), starlark.MakeInt(5))

	_, err := workflow.Outputs(outputsOf(t, starlark.String("count"), typo))
	require.ErrorContains(t, err, `outputs "count": `)
	require.ErrorContains(t, err, "minimun")

	_, err = workflow.WaitSchema(typo)
	require.ErrorContains(t, err, "minimun")
}

func TestCheck_RefusesAMisspelledKeywordOfASchema(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n    wait(name = \"w\", schema = {\"type\": \"integer\", \"minimun\": 5})\n")

	require.NotEmpty(t, got)
	assert.Contains(t, got[0], "minimun")
}
