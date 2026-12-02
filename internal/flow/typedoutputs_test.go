package flow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/schema"
	"github.com/tobocop2/beehest/internal/workflow"
)

// typedFlow declares one typed output v and fails with the Starlark type of the value it reads, unless it is the wanted one.
func typedFlow(shape, want string, tries int) string {
	return "def main(item):\n    r = agent(name = \"t\", prompt = \"p.md\", model = \"sonnet\", outputs = {\"v\": " + shape + "}, output_tries = " + strconv.Itoa(tries) + ")\n    if type(r.v) != \"" + want + "\":\n        fail(\"TYPE:\" + type(r.v))\n"
}

func failureText(t *testing.T, out string, err error) string {
	t.Helper()

	require.Error(t, err)

	return out + err.Error()
}

func TestDryRun_ATypedOutputReachesTheWorkflowWithItsJSONType(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ shape, value, want string }{
		"integer": {`{"type": "integer"}`, `3`, "int"},
		"number":  {`{"type": "number"}`, `3.5`, "float"},
		"boolean": {`{"type": "boolean"}`, `true`, "bool"},
		"null":    {`{"type": "null"}`, `null`, "NoneType"},
		"array":   {`{"type": "array"}`, `[1]`, "list"},
		"object":  {`{"type": "object"}`, `{"a": 1}`, "dict"},
		"string":  {`{"type": "string"}`, `"abc"`, "string"},
		"3.0":     {`{"type": "integer"}`, `3.0`, "float"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, err := dryWithFixture(t, typedFlow(test.shape, test.want, 1), `{"agent:t": {"outputs": {"v": `+test.value+`}}}`)

			require.NoError(t, err, out)
		})
	}
}

func TestDryRun_AnOutputThatMissesItsSchemaFailsTheStepAndNamesTheOutput(t *testing.T) {
	t.Parallel()

	out, err := dryWithFixture(t, typedFlow(`{"type": "integer"}`, "int", 1), `{"agent:t": {"outputs": {"v": "3"}}}`)

	got := failureText(t, out, err)

	assert.Contains(t, got, `the output "v" does not fit its schema`)
	assert.Contains(t, got, "want integer")
}

func TestDryRun_ANestedMisfitNamesItsPath(t *testing.T) {
	t.Parallel()

	out, err := dryWithFixture(t, typedFlow(`{"type": "array", "items": {"type": "string"}}`, "list", 1), `{"agent:t": {"outputs": {"v": ["a", 2]}}}`)

	assert.Contains(t, failureText(t, out, err), "at /1:")
}

func TestDryRun_OutputTriesRunsTheStepAgainAfterAMisfit(t *testing.T) {
	t.Parallel()

	out, err := dryWithFixture(t, typedFlow(`{"type": "integer"}`, "int", 2), `{"agent:t": [{"outputs": {"v": "x"}}, {"outputs": {"v": 3}}]}`)

	require.NoError(t, err, out)
}

func TestDryRun_TwoMisfitsEndTheStepWithTheLastOne(t *testing.T) {
	t.Parallel()

	out, err := dryWithFixture(t, typedFlow(`{"type": "integer"}`, "int", 2), `{"agent:t": [{"outputs": {"v": "x"}}, {"outputs": {"v": true}}]}`)

	assert.Contains(t, failureText(t, out, err), `the output "v" does not fit its schema`)
}

func TestDryRun_ATypedOutputWithNoFixtureValueGetsTheExampleOfItsSchema(t *testing.T) {
	t.Parallel()

	text := "def main(item):\n    r = agent(name = \"t\", prompt = \"p.md\", model = \"sonnet\", outputs = {\"count\": {\"type\": \"integer\"}, \"flag\": {\"type\": \"boolean\"}, \"tag\": {\"enum\": [\"a\", \"b\"]}, \"all\": {\"type\": \"array\"}, \"any\": {}})\n" +
		"    if r.count != 0 or r.flag != False or r.tag != \"a\" or r.all != [] or r.any != None:\n        fail(\"DRYDEFAULT\")\n"

	out, err := dryWithFixture(t, text, `{"agent:t": {}}`)

	require.NoError(t, err, out)
}

func TestDryRun_AListOutputStaysTextAndRefusesAJSONNumber(t *testing.T) {
	t.Parallel()

	list := "def main(item):\n    r = agent(name = \"t\", prompt = \"p.md\", model = \"sonnet\", outputs = [\"n\"])\n    if r.n != \"0\":\n        fail(\"DRYLIST:\" + r.n)\n"

	out, err := dryWithFixture(t, list, `{"agent:t": {}}`)
	require.NoError(t, err, out)

	out, err = dryWithFixture(t, list, `{"agent:t": {"outputs": {"n": 7}}}`)
	assert.Contains(t, failureText(t, out, err), `the output "n" must be a string`)
}

func TestDryAgents_AShapeThatDoesNotCompileFailsTheRun(t *testing.T) {
	t.Parallel()

	_, err := dryAgents{}.Run(t.Context(), AgentRequest{
		Outputs: []string{"v"}, Shapes: map[string]json.RawMessage{"v": json.RawMessage(`{"type": "nonsense"}`)}, OutputFile: filepath.Join(t.TempDir(), "o", "output.json"),
	})

	require.ErrorContains(t, err, `the schema of the output "v"`)
}

func TestDeclaredValue_ATypedOutputTakesNullWhenItsSchemaDoes(t *testing.T) {
	t.Parallel()

	nullable, err := schema.Compile([]byte(`{"type": ["integer", "null"]}`))
	require.NoError(t, err)

	typed := workflow.Output{Name: "v", Schema: nullable}
	list := workflow.Output{Name: "v"}

	value, problem := declaredValue(map[string]json.RawMessage{"v": json.RawMessage("null")}, typed)
	assert.Empty(t, problem)

	null, isRaw := value.(json.RawMessage)

	require.True(t, isRaw)
	assert.JSONEq(t, "null", string(null))

	_, problem = declaredValue(map[string]json.RawMessage{}, typed)
	assert.Equal(t, `the agent did not write the output "v"`, problem)

	_, problem = declaredValue(map[string]json.RawMessage{"v": json.RawMessage("null")}, list)
	assert.Equal(t, `the agent did not write the output "v"`, problem)

	text, problem := declaredValue(map[string]json.RawMessage{"v": json.RawMessage(`"x"`)}, list)
	assert.Empty(t, problem)
	assert.Equal(t, "x", text)
}

func TestAgentArgs_ShapesAreLeftOutForAnOutputOfTheListForm(t *testing.T) {
	t.Parallel()

	typed, err := schema.Compile([]byte(`{"type": "integer"}`))
	require.NoError(t, err)

	assert.Nil(t, agentArgs{declared: []workflow.Output{{Name: "a"}, {Name: "b"}}}.shapes())

	both := agentArgs{declared: []workflow.Output{{Name: "a"}, {Name: "n", Schema: typed}, {Name: "m", Schema: typed}}}

	assert.Equal(t, map[string]json.RawMessage{"n": json.RawMessage(`{"type": "integer"}`), "m": json.RawMessage(`{"type": "integer"}`)}, both.shapes())
	assert.Equal(t, []string{"a", "n", "m"}, both.names())
}

func TestReadOutputs_ATypedValueStaysRawJSONInTheResult(t *testing.T) {
	t.Parallel()

	typed, err := schema.Compile([]byte(`{"type": "object"}`))
	require.NoError(t, err)

	file := filepath.Join(t.TempDir(), "output.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"v": {"a": [1, 2.50]}}`), 0o600))

	args := agentArgs{file: file, declared: []workflow.Output{{Name: "v", Schema: typed}}}
	outputs := map[string]any{"stop": ""}

	require.Empty(t, args.readOutputs(outputs, nil))

	raw, isRaw := outputs["v"].(json.RawMessage)

	require.True(t, isRaw)
	assert.JSONEq(t, `{"a": [1, 2.50]}`, string(raw))
}

func TestDryRun_ANullFixtureValueOfAListOutputIsTheEmptyText(t *testing.T) {
	t.Parallel()

	text := "def main(item):\n    r = agent(name = \"t\", prompt = \"p.md\", model = \"sonnet\", outputs = [\"v\"])\n    if r.v != \"\":\n        fail(\"NULLVALUE:\" + r.v)\n"

	out, err := dryWithFixture(t, text, `{"agent:t": {"outputs": {"v": null}}}`)

	require.NoError(t, err, out)
}

func TestDryRun_ANullFixtureValueOfATypedOutputStaysNull(t *testing.T) {
	t.Parallel()

	out, err := dryWithFixture(t, typedFlow(`{"type": "null"}`, "NoneType", 1), `{"agent:t": {"outputs": {"v": null}}}`)
	require.NoError(t, err, out)

	out, err = dryWithFixture(t, typedFlow(`{"type": "integer"}`, "int", 1), `{"agent:t": {"outputs": {"v": null}}}`)
	assert.Contains(t, failureText(t, out, err), `the output "v" does not fit its schema`)
}
