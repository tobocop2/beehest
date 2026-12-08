package workflow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseDocs_ReadsAKeywordWithADefaultAndOneWithout(t *testing.T) {
	t.Parallel()

	got := parseDocs("\nedits = True: true when the step may change files.\nlabel: free text: it never changes the step.\nnot an entry\n")

	assert.Equal(t, map[string]KeywordDoc{
		"edits": {Doc: "true when the step may change files.", Default: "True"},
		"label": {Doc: "free text: it never changes the step."},
	}, got)
}

func TestKeywordDocs_EveryLineOfTheDocTextsIsAnEntry(t *testing.T) {
	t.Parallel()

	lines := 0

	for _, text := range []string{agentDocs, commandDocs, writeDocs, waitDocs, valueDocs, moduleDocs} {
		for _, line := range strings.Split(text, "\n") {
			if line != "" {
				lines++
			}
		}
	}

	entries := 0
	for _, keywords := range KeywordDocs() {
		entries += len(keywords)
	}

	assert.Equal(t, lines, entries)
}

func TestKeywordDocs_EntryNamesABuiltinAndAKeywordOfItsSignature(t *testing.T) {
	t.Parallel()

	for builtin, keywords := range KeywordDocs() {
		params, signed := Signature(builtin)
		require.True(t, signed, "the docs name %s, which has no signature", builtin)

		names := map[string]bool{}
		for _, p := range params {
			names[p.Name] = true
		}

		for keyword := range keywords {
			assert.True(t, names[keyword], "the docs of %s name the keyword %s, which its signature lacks", builtin, keyword)
		}
	}
}

func TestDescribed_GivesTheDocAndTheDefaultAndLeavesAnUndocumentedKeywordEmpty(t *testing.T) {
	t.Parallel()

	params, _ := Signature(agentName)
	docs := KeywordDocs()
	described := Described(docs, agentName, params)
	byName := map[string]Param{}

	for _, p := range described {
		byName[p.Name] = p
	}

	assert.Equal(t, "True", byName["edits"].Default)
	assert.Equal(t, "1", byName["output_tries"].Default)
	assert.NotEmpty(t, byName["prompt"].Doc)
	assert.Empty(t, byName["prompt"].Default)

	for _, p := range Described(docs, agentName, []Param{{Name: "no_such_keyword"}}) {
		assert.Empty(t, p.Doc, p.Name)
	}

	for _, p := range Described(docs, "no_such_builtin", []Param{{Name: "prompt"}}) {
		assert.Empty(t, p.Doc, p.Name)
	}
}

func TestDescribed_ReadsTheDocsItIsGivenAndParsesNoDocText(t *testing.T) {
	t.Parallel()

	given := Docs{agentName: {"prompt": {Doc: "the given doc", Default: "given"}}}

	described := Described(given, agentName, []Param{{Name: "prompt"}, {Name: "model"}})

	assert.Equal(t, "the given doc", described[0].Doc)
	assert.Equal(t, "given", described[0].Default)
	assert.Empty(t, described[1].Doc, "the model keyword has a doc in the doc text, but not in the docs that the call got")
}
