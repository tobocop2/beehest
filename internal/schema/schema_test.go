package schema_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/schema"
)

func compile(t *testing.T, text string) *schema.Schema {
	t.Helper()

	compiled, err := schema.Compile([]byte(text))
	require.NoError(t, err)

	return compiled
}

func TestCompile_RefusesAReferenceThatLeavesTheSchema(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"http":     `{"$ref": "http://127.0.0.1:9/x.json"}`,
		"file":     `{"$ref": "file:///etc/passwd"}`,
		"relative": `{"properties": {"a": {"$ref": "other.json"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := schema.Compile([]byte(text))

			require.Error(t, err)
			assert.Contains(t, err.Error(), "a $ref may only name this schema")
		})
	}
}

func TestCompile_TakesAReferenceInsideTheSchema(t *testing.T) {
	t.Parallel()

	compiled := compile(t, `{"$defs": {"n": {"type": "integer"}}, "type": "object", "properties": {"a": {"$ref": "#/$defs/n"}}}`)

	require.NoError(t, compiled.Check([]byte(`{"a": 3}`)))
	require.Error(t, compiled.Check([]byte(`{"a": "x"}`)))
}

func TestCompile_RefusesText(t *testing.T) {
	t.Parallel()

	_, err := schema.Compile([]byte(`integer`))
	require.ErrorContains(t, err, "the schema is not JSON")

	_, err = schema.Compile([]byte(`{"type": "nonsense"}`))
	require.Error(t, err)
}

func TestSchema_JSONIsTheTextThatCompiled(t *testing.T) {
	t.Parallel()

	assert.JSONEq(t, `{"type": "integer"}`, string(compile(t, `{"type": "integer"}`).JSON()))
}

func TestCheck_NamesThePathAndTheReasonOfTheFirstMisfit(t *testing.T) {
	t.Parallel()

	compiled := compile(t, `{"type": "array", "items": {"type": "string"}}`)

	require.NoError(t, compiled.Check([]byte(`["a", "b"]`)))

	err := compiled.Check([]byte(`["a", 2]`))

	var misfit *schema.Misfit

	require.ErrorAs(t, err, &misfit)
	assert.Equal(t, "/1", misfit.Path)
	assert.Contains(t, misfit.Reason, "want string")
	assert.Equal(t, "at /1: "+misfit.Reason, err.Error())
}

func TestCheck_NamesNoPathForTheWholeValue(t *testing.T) {
	t.Parallel()

	err := compile(t, `{"type": "integer"}`).Check([]byte(`"abc"`))

	var misfit *schema.Misfit

	require.ErrorAs(t, err, &misfit)
	assert.Empty(t, misfit.Path)
	assert.Equal(t, misfit.Reason, err.Error())
	assert.Contains(t, err.Error(), "want integer")
}

func TestCheck_RefusesText(t *testing.T) {
	t.Parallel()

	err := compile(t, `{}`).Check([]byte(`abc`))

	require.ErrorContains(t, err, "the value is not JSON")
}

func TestCheckText_TestsTheTextAsAJSONString(t *testing.T) {
	t.Parallel()

	require.NoError(t, compile(t, `{"type": "string"}`).CheckText("500"))
	require.NoError(t, compile(t, `{"type": "string", "minLength": 2}`).CheckText("ab"))
	require.ErrorContains(t, compile(t, `{"type": "integer"}`).CheckText("500"), "integer")
}

func TestCheck_FollowsTheTypeRuleOfJSONSchema(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		schema, value string
		fits          bool
	}{
		{`{"type": "integer"}`, `3`, true},
		{`{"type": "integer"}`, `3.0`, true},
		{`{"type": "integer"}`, `3.5`, false},
		{`{"type": "number"}`, `3`, true},
		{`{"type": "number"}`, `"3"`, false},
		{`{"type": "null"}`, `null`, true},
		{`{"enum": ["a", "b"]}`, `"c"`, false},
		{`true`, `[1]`, true},
		{`false`, `[1]`, false},
	} {
		err := compile(t, tc.schema).Check([]byte(tc.value))

		assert.Equal(t, tc.fits, err == nil, "%s against %s", tc.value, tc.schema)
	}
}

func TestExample_IsAValueTheSchemaTakes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ schema, want string }{
		{`{"enum": ["a", "b"], "type": "string"}`, `"a"`},
		{`{"const": 7}`, `7`},
		{`{"type": "integer"}`, `0`},
		{`{"type": "number"}`, `0`},
		{`{"type": "boolean"}`, `false`},
		{`{"type": "string"}`, `""`},
		{`{"type": "array"}`, `[]`},
		{`{"type": "object"}`, `{}`},
		{`{"type": "null"}`, `null`},
		{`{"type": ["integer", "null"]}`, `0`},
		{`{}`, `null`},
		{`true`, `null`},
	} {
		assert.Equal(t, tc.want, string(compile(t, tc.schema).Example()), tc.schema)
	}
}

func TestCompile_RefusesAKeywordThatNoVocabularyOfTheDraftDefines(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ name, text, keyword string }{
		{"a misspelled constraint", `{"type": "integer", "minimun": 5}`, "minimun"},
		{"a misspelled type keyword", `{"typ": "integer"}`, "typ"},
		{"in a property", `{"type": "object", "properties": {"a": {"typ": "integer"}}}`, "typ"},
		{"in the items of an array", `{"type": "array", "items": {"minLenght": 2}}`, "minLenght"},
		{"in a definition", `{"$defs": {"n": {"enumm": [1]}}, "$ref": "#/$defs/n"}`, "enumm"},
		{"in an allOf branch", `{"allOf": [{"maximun": 1}]}`, "maximun"},
		{"an extension keyword", `{"type": "string", "x-note": 1}`, "x-note"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := schema.Compile([]byte(test.text))

			require.ErrorContains(t, err, "does not define")
			assert.Contains(t, err.Error(), test.keyword)
			assert.NotContains(t, err.Error(), "\n", "the reason is one line")
		})
	}
}

func TestCompile_TakesEveryKeywordOfTheVocabulariesAndTreatsFormatAsAnAnnotation(t *testing.T) {
	t.Parallel()

	compiled := compile(t, `{"$schema": "https://json-schema.org/draft/2020-12/schema", "$comment": "c", "title": "t", "description": "d", "default": "x", "examples": ["x"],
		"deprecated": false, "readOnly": false, "type": "string", "minLength": 1, "format": "email", "contentEncoding": "base64", "contentMediaType": "text/plain"}`)

	require.NoError(t, compiled.Check([]byte(`"not an email"`)), "format is an annotation and never refuses a value")
	require.Error(t, compiled.Check([]byte(`""`)))
}
