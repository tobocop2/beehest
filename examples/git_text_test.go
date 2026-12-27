package examples_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
)

// folderGit matches a git command that works on the repository of the folder it runs in or names. A global setting is none.
var folderGit = regexp.MustCompile(`git -C |git worktree (add|remove|move|prune)|git config (--unset|user\.)|git commit --amend|git rebase -i`)

// globalGit matches a git command for a global setting. It reads no repository when it runs in the home folder.
var globalGit = regexp.MustCompile(`git config --global`)

// shellMessage matches the first quoted text of a shell command that prints a message.
var shellMessage = regexp.MustCompile(`\b(?:echo|printf|die|fail)\s+("[^"]*"|'[^']*')`)

// gitTextSites are the files and the folders that the scan reads.
var gitTextSites = []string{"../cmd", "../internal", "../examples", "../docs", "../scripts", "../plugins", "../site", "../packaging", "../README.md", "../CONTRIBUTING.md"}

// gitScripts are the files whose texts are scripts that beehest runs, and no message for a person.
var gitScripts = map[string]bool{"../internal/gate/program.go": true, "../internal/sandbox/contract/contract.go": true}

const (
	engineCall = "the sentence says what beehest itself runs"
	valueName  = "the sentence names a value and asks for no command"
	openText   = "open: the example does not change before its proof run"
)

// reviewedGitTexts are the parts of a text that name such a command, each with the reason why it stays.
var reviewedGitTexts = []struct{ path, part, reason string }{
	{"../docs/design/configuration.md", "has another `git config user.email` stops", valueName},
	{"../docs/design/durable-loop.md", "`git worktree remove` and `git worktree prune` delete it", engineCall},
	{"../docs/design/sandbox.md", "makes the empty folder before `git worktree add`", engineCall},
	{"../docs/design/sandbox.md", "removes the empty folder after `git worktree remove`", engineCall},
	{"../docs/design/sandbox.md", "the keys that `git clone`, `git worktree add` and a local identity write", engineCall},
	{"../docs/design/sandbox.md", "It never runs `git worktree prune`", engineCall},
	{"../docs/design/workflow-files.md", "moves the whole worktree with `git worktree move`", engineCall},
	{"../docs/design/workflow-files.md", "`git config user.name` and `bd --version` print their values", valueName},
	{"../examples/remediation/workflow.star", "`git commit --amend` for the last commit, `git rebase -i` for an earlier one", openText},
	{"../examples/remediation/workflow.star", "Run `git config user.email %s` in the clone", openText},
}

// textsOf returns the texts of a file: the string literals of a Go file or a workflow file, the messages of a shell script and the lines of a document. Any other file has none.
func textsOf(t *testing.T, path string) []string {
	t.Helper()

	switch filepath.Ext(path) {
	case ".go":
		return goTexts(t, path)
	case ".star":
		return starTexts(t, path)
	case ".sh":
		var texts []string
		for _, found := range shellMessage.FindAllStringSubmatch(fileText(t, path), -1) {
			texts = append(texts, found[1])
		}

		return texts
	case ".md", ".html":
		return strings.Split(fileText(t, path), "\n")
	}

	return nil
}

func fileText(t *testing.T, path string) string {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // the test reads the files of its own repository
	require.NoError(t, err)

	return string(text)
}

func goTexts(t *testing.T, path string) []string {
	t.Helper()

	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	require.NoError(t, err)

	var texts []string

	ast.Inspect(parsed, func(node ast.Node) bool {
		if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
			text, err := strconv.Unquote(literal.Value)
			require.NoError(t, err)

			texts = append(texts, text)
		}

		return true
	})

	return texts
}

func starTexts(t *testing.T, path string) []string {
	t.Helper()

	parsed, err := model.StarlarkFileOptions().Parse(path, nil, 0)
	require.NoError(t, err)

	var texts []string

	syntax.Walk(parsed, func(node syntax.Node) bool {
		if literal, ok := node.(*syntax.Literal); ok {
			if text, ok := literal.Value.(string); ok {
				texts = append(texts, text)
			}
		}

		return true
	})

	return texts
}

// gitTextFiles lists the files of the sites, without the test files, the test data and the scripts that beehest runs.
func gitTextFiles(t *testing.T) []string {
	t.Helper()

	var files []string

	for _, site := range gitTextSites {
		require.NoError(t, filepath.WalkDir(site, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if entry.IsDir() && entry.Name() == "testdata" {
				return filepath.SkipDir
			}

			path = filepath.ToSlash(path)
			if !entry.IsDir() && !strings.HasSuffix(path, "_test.go") && !gitScripts[path] {
				files = append(files, path)
			}

			return nil
		}))
	}

	return files
}

// withoutReviewed takes the reviewed parts of the file out of the text and marks each one in seen.
func withoutReviewed(path, text string, seen map[string]bool) string {
	for _, one := range reviewedGitTexts {
		if one.path == path && strings.Contains(text, one.part) {
			seen[one.part] = true
			text = strings.ReplaceAll(text, one.part, "")
		}
	}

	return text
}

func TestGitTexts_NoMessageNamesAGitCommandForAFolderOfBeehest(t *testing.T) {
	t.Parallel()

	read, seen, global := map[string]int{}, map[string]bool{}, 0

	for _, path := range gitTextFiles(t) {
		read[filepath.Ext(path)]++

		for _, text := range textsOf(t, path) {
			assert.NotRegexp(t, folderGit, withoutReviewed(path, text, seen), "%s: say what to do in words, or name a beehest command", path)

			if filepath.Ext(path) != ".md" && globalGit.MatchString(text) {
				global++

				assert.Contains(t, text, "home folder", "%s: say that the command runs in the home folder", path)
			}
		}
	}

	for _, kind := range []string{".go", ".star", ".sh", ".md"} {
		assert.Greater(t, read[kind], 10, "the scan reads the %s files", kind)
	}

	assert.Positive(t, global, "the scan finds the messages that name a global setting")

	for _, one := range reviewedGitTexts {
		assert.True(t, seen[one.part], "%s no longer holds %q (%s): remove its row", one.path, one.part, one.reason)
	}
}

func TestGitTexts_TheScanFindsACommandInEachKindOfFile(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"a.go":   "package a\n\nconst fix = \"run git -C x status\"\n",
		"a.star": "fix = \"run git -C x status\"\n",
		"a.sh":   "git -C x fetch\necho \"run git -C x status\"\n",
		"a.md":   "# Fix\n\nrun git -C x status\n",
	} {
		path := filepath.Join(t.TempDir(), name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

		assert.Len(t, folderGit.FindAllString(strings.Join(textsOf(t, path), "\n"), -1), 1, name)
	}
}
