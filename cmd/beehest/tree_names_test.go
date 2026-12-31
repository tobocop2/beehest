package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

// The engine names no method. This test walks the files git lists, except examples/remediation and its tests, and fails on a name that belongs to the method of one owner.
// Each name is spelled from fragments, so this file does not match itself.
var forbiddenNames = []methodName{
	anyCase("blast" + "-radius-" + "review"),
	anyCase("diff-" + "against-" + "oracle"),
	anyCase("orchestrated-" + "remedia" + "tion"),
	anyCase("cross-" + "cutting-" + "api-change"),
	anyCase("systems-" + "au" + "dit"),
	anyCase("pr-" + "history-" + "cleanup"),
	anyCase("plan-" + "vs-" + "conventions"),
	anyCase("cloud-" + "ho" + "st"),
	anyCase("verify-" + "backlog-" + "against-merge"),
	anyCase("documentation-" + "polish" + "ing"),
	anyCase("multi-" + "la" + "ng"),
	anyCase("ci-" + "fi" + "x"),
	anyCase("brood" + "bee"),
	anyCase("lang" + "graph"),
}

// methodName is a pattern and the text in lower case that each of its matches holds.
type methodName struct {
	part    string
	pattern *regexp.Regexp
}

// anyCase is the name that matches the plain text in any case.
func anyCase(text string) methodName {
	return methodName{part: text, pattern: regexp.MustCompile("(?i)" + text)}
}

// foldCase is the data in lower case, with the long s as an s, as a pattern that takes any case reads it.
func foldCase(data []byte) []byte {
	return bytes.ReplaceAll(bytes.ToLower(data), []byte("\u017f"), []byte("s"))
}

// matches returns one line for each name that the data holds. folded is foldCase of the data: a plain search in it is cheap, and it spares the patterns.
func matches(rel string, data, folded []byte, names []methodName) []string {
	var hits []string
	for _, name := range names {
		if bytes.Contains(folded, []byte(name.part)) && name.pattern.Match(data) {
			hits = append(hits, rel+" matches "+name.pattern.String())
		}
	}
	return hits
}

// languageNames are the name of a language and the extension of its files. The engine names them only in the files of stubFiles and in identifierList.
var languageNames = []methodName{
	{part: "py" + "thon", pattern: regexp.MustCompile(`(?i)\bpy` + `thon\b`)},
	{part: ".p" + "y", pattern: regexp.MustCompile(`[A-Za-z0-9_]\.p` + `y\b`)},
}

// stubFiles are the files that write or describe the stubs for a Starlark language server. The server reads only files of one language, so these files name it and its extension.
// Each entry is a folder prefix or a file prefix.
var stubFiles = []string{"internal/stubgen/", "internal/cli/workflowstubs", "docs/design/workflow-api.md"}

// writesStubs is true for a file of stubFiles.
func writesStubs(rel string) bool {
	for _, prefix := range stubFiles {
		if strings.HasPrefix(rel, prefix) {
			return true
		}
	}
	return false
}

// identifierList is the copy of the SPDX identifier list that the notices check reads. Some identifiers hold the language name.
const identifierList = "scripts/licences/spdx-ids.txt" //nolint:misspell // the name of the folder in the repository

// methodExample is the example that holds the method. The scan skips it. The test that no core test reads the examples folder allows this one constant by name (see allowedExampleConstants).
const methodExample = "examples/remediation"

// methodExampleTests holds the tests of the method example. The scan skips it too.
const methodExampleTests = "exampletest/remediation"

// exempt is true for the files of the method example and of its tests.
func exempt(rel string) bool {
	for _, folder := range []string{methodExample, methodExampleTests} {
		if rel == folder || strings.HasPrefix(rel, folder+"/") {
			return true
		}
	}
	return false
}

// withoutMethod returns the paths that are not files of the method example.
func withoutMethod(paths []string) []string {
	var kept []string
	for _, rel := range paths {
		if rel != "" && !exempt(rel) {
			kept = append(kept, rel)
		}
	}
	return kept
}

// namesIn returns one line for each forbidden name that the file holds. A binary file holds none.
func namesIn(tree fs.FS, rel string) ([]string, error) {
	data, err := fs.ReadFile(tree, rel)
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, nil
	}
	folded := foldCase(data)
	hits := matches(rel, data, folded, forbiddenNames)
	if !writesStubs(rel) && rel != identifierList {
		hits = append(hits, matches(rel, data, folded, languageNames)...)
	}
	return hits, nil
}

func TestNamesIn_MatchesEveryNameInAnyCase(t *testing.T) {
	t.Parallel()

	for _, word := range []string{"Brood" + "bee", "BROOD" + "BEE", "Py" + "thon", "PY" + "THON", "Ci-" + "Fix", "Blast-" + "Radius-Review"} {
		tree := fstest.MapFS{"note.md": {Data: []byte("written in " + word + " here")}}
		hits, err := namesIn(tree, "note.md")
		require.NoError(t, err)
		require.NotEmpty(t, hits, word)
	}
}

func TestNamesIn_FindsEachForbiddenNameInUpperCaseAndWithALongS(t *testing.T) {
	t.Parallel()

	for _, name := range forbiddenNames {
		for _, word := range []string{strings.ToUpper(name.part), strings.ReplaceAll(name.part, "s", "\u017f")} {
			hits, err := namesIn(fstest.MapFS{"note.md": {Data: []byte("the " + word + " here")}}, "note.md")
			require.NoError(t, err)
			require.Len(t, hits, 1, word)
		}
	}
}

func TestNamesIn_LeavesPlainWordsAlone(t *testing.T) {
	t.Parallel()

	tree := fstest.MapFS{"note.md": {Data: []byte("a pythonic style, no names")}}
	hits, err := namesIn(tree, "note.md")
	require.NoError(t, err)
	require.Empty(t, hits)
}

func TestNamesIn_AllowsTheLanguageNameOnlyInTheStubFilesAndTheIdentifierList(t *testing.T) {
	t.Parallel()

	text := []byte("stubs in Py" + "thon, file beehest." + "py")

	for rel, want := range map[string]bool{
		"internal/stubgen/stubgen.go":                    false,
		"internal/cli/workflowstubs.go":                  false,
		"docs/design/workflow-api.md":                    false,
		"internal/stubgenx/other.go":                     true,
		"internal/cli/check.go":                          true,
		"docs/design/workflow-files.md":                  true,
		identifierList:                                   false,
		path.Join(path.Dir(identifierList), "lines.tsv"): true,
	} {
		hits, err := namesIn(fstest.MapFS{rel: {Data: text}}, rel)
		require.NoError(t, err)
		require.Equal(t, want, len(hits) > 0, rel)
	}
}

func TestNamesIn_LeavesMethodWordsAloneInAnyFile(t *testing.T) {
	t.Parallel()

	for _, word := range []string{"round", "Rounds", "lane", "orchestrator", "profile"} {
		tree := fstest.MapFS{"docs/note.star": {Data: []byte("# a " + word + " here")}}
		hits, err := namesIn(tree, "docs/note.star")
		require.NoError(t, err)
		require.Empty(t, hits, word)
	}
}

func TestExempt_HoldsTheMethodExampleOnly(t *testing.T) {
	t.Parallel()

	for _, rel := range []string{methodExample, methodExample + "/workflow.star", methodExampleTests + "/merge_test.go"} {
		require.True(t, exempt(rel), rel)
	}
	for _, rel := range []string{
		methodExample + "x/workflow.star",
		methodExampleTests + "x/merge_test.go",
		"cmd/beehest/testdata/e2e/other.txt",
		"cmd/beehest/testdata/e2e/round-full-landing.txt",
		"cmd/beehest/testdata/e2e/" + "round-full.txt.bak",
	} {
		require.False(t, exempt(rel), rel)
	}

	sibling := fstest.MapFS{"cmd/beehest/testdata/e2e/other.txt": {Data: []byte("skill blast" + "-radius-" + "review")}}
	hits, err := namesIn(sibling, "cmd/beehest/testdata/e2e/other.txt")
	require.NoError(t, err)
	require.NotEmpty(t, hits, "another script of the folder that names the skill is still caught")
}

func TestWithoutMethod_KeepsEveryPathButTheFilesOfTheMethodExample(t *testing.T) {
	t.Parallel()

	sibling := path.Join(path.Dir(methodExample), "local", "workflow.star")
	got := withoutMethod([]string{"", sibling, methodExample + "/workflow.star", methodExample, "cmd/beehest/main.go", methodExample + "x/a.star"})

	require.Equal(t, []string{sibling, "cmd/beehest/main.go", methodExample + "x/a.star"}, got)
}

// trackedFiles lists the files git tracks, plus the files it would not ignore, except the method example.
func trackedFiles(t *testing.T, root string) []string {
	t.Helper()
	list := exec.CommandContext(t.Context(), "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	list.Dir = root
	out, err := list.Output()
	require.NoError(t, err)
	return withoutMethod(strings.Split(string(out), "\x00"))
}

func TestTree_HoldsNoNameOfTheMethod(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	tree := os.DirFS(root)

	var hits []string
	for _, rel := range trackedFiles(t, root) {
		info, statErr := fs.Stat(tree, rel)
		if errors.Is(statErr, fs.ErrNotExist) || (statErr == nil && !info.Mode().IsRegular()) {
			continue
		}
		require.NoError(t, statErr)
		found, readErr := namesIn(tree, rel)
		require.NoError(t, readErr)
		hits = append(hits, found...)
	}
	require.Empty(t, hits, "the engine names the method of one owner:\n%s", strings.Join(hits, "\n"))
}
