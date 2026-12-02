package main

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/codex"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/chatcommands"
)

// The chat commands come from one list, internal/chatcommands. The files of the Claude Code plugin, the OpenCode command files and the Codex skills are generated from it.
// `make chat-commands` rewrites them: it runs these tests with -update.

const (
	pluginsFolder   = "../../plugins"
	opencodeFolder  = "../../plugins/opencode"
	generatedFolder = 0o750
	generatedFile   = 0o600
)

var updateChatCommands = flag.Bool("update", false, "rewrite the generated chat command files from the list")

// generatedChatFiles returns the text of every generated file, keyed by its path below the plugins folder.
func generatedChatFiles() map[string]string {
	files := map[string]string{}
	for _, c := range chatcommands.All() {
		files["claude-code/"+claude.CommandPath(c)] = claude.RenderCommand(c)
		files["opencode/"+opencode.CommandPath(c)] = opencode.RenderCommand(c)

		for name, text := range codex.CommandFiles(c) {
			files["codex/"+name] = text
		}
	}

	return files
}

// writeChatFiles writes each file below the plugins folder.
func writeChatFiles(t *testing.T, files map[string]string) {
	t.Helper()

	for name, text := range files {
		target := filepath.Join(pluginsFolder, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(target), generatedFolder))
		require.NoError(t, os.WriteFile(target, []byte(text), generatedFile))
	}
}

// strayFiles returns the files of the two command folders that the list does not generate. The guide skill of the Claude Code plugin is written by hand.
func strayFiles(t *testing.T, files map[string]string) []string {
	t.Helper()

	var stray []string
	for _, pattern := range []string{"claude-code/skills/*/SKILL.md", "opencode/commands/*.md", "codex/skills/*/SKILL.md", "codex/skills/*/agents/openai.yaml"} {
		found, err := filepath.Glob(filepath.Join(pluginsFolder, pattern))
		require.NoError(t, err)
		for _, file := range found {
			name, err := filepath.Rel(pluginsFolder, file)
			require.NoError(t, err)
			if _, known := files[filepath.ToSlash(name)]; !known && name != filepath.Join("claude-code", "skills", "beehest", "SKILL.md") {
				stray = append(stray, name)
			}
		}
	}

	return stray
}

func TestChatCommands_FilesMatchTheList(t *testing.T) {
	t.Parallel()

	files := generatedChatFiles()
	if *updateChatCommands {
		writeChatFiles(t, files)
	}

	for name, want := range files {
		got, err := fs.ReadFile(os.DirFS(pluginsFolder), name)
		require.NoError(t, err, "run make chat-commands")
		assert.Equal(t, want, string(got), "%s differs from the list: run make chat-commands", name)
	}
	assert.Empty(t, strayFiles(t, files), "a command file that the list does not name: delete it or add the command to the list")
}

func TestChatCommands_RunOnlyRealSubcommands(t *testing.T) {
	t.Parallel()

	tree := readTree(t)
	for _, c := range chatcommands.All() {
		require.NotEmpty(t, c.Runs, c.Name)
		for _, sub := range c.Runs {
			assert.Empty(t, tree.problemsOf("beehest "+sub), "%s runs %s", c.Name, sub)
		}
	}
}

var positionalArgument = regexp.MustCompile(`\$[0-9]`)

func TestChatCommands_TextIsSafeForOpenCode(t *testing.T) {
	t.Parallel()

	names := map[string]bool{}
	for _, c := range chatcommands.All() {
		assert.False(t, names[c.Name], "the name %s is listed twice", c.Name)
		names[c.Name] = true
		// OpenCode runs !`cmd` outside its permission flow and replaces $1 and $2.
		assert.NotContains(t, c.Body, "!`", c.Name)
		assert.False(t, positionalArgument.MatchString(c.Body), c.Name)
		// A description with a colon or a hash is a YAML error in a plain scalar.
		assert.NotContains(t, c.Help, ": ", c.Name)
		assert.NotContains(t, c.Help, "#", c.Name)
		assert.NotContains(t, opencode.RenderCommand(c), "/beehest:", c.Name)
		assert.NotContains(t, c.Text(func(name string) string { return "/" + name }), "{{cmd", c.Name)
	}
}

// opencodeProblems returns every way the OpenCode folder breaks its rules: a missing command file, a file with no description, or a beehest command line that the real command tree refuses.
func opencodeProblems(folder fs.FS, tree beehestTree) []string {
	var problems []string
	for _, action := range pluginActions {
		file := "commands/beehest-" + action + ".md"
		text, err := fs.ReadFile(folder, file)
		if err != nil {
			problems = append(problems, "no command file "+file)
			continue
		}
		problems = append(problems, missingKeys(file, string(text), "description")...)
		if len(beehestLinesIn(string(text))) == 0 {
			problems = append(problems, file+" runs no beehest command")
		}
	}

	return append(problems, commandLineProblems(folder, tree, "commands/*.md")...)
}

func TestOpenCodeCommands_FolderIsSound(t *testing.T) {
	t.Parallel()

	assert.Empty(t, opencodeProblems(os.DirFS(filepath.Clean(opencodeFolder)), readTree(t)))
}

func TestOpenCodeProblems_NamesEachBrokenRule(t *testing.T) {
	t.Parallel()

	tree := readTree(t)
	good := "---\ndescription: \"d\"\n---\n\n```sh\nbeehest status\n```\n"
	cases := []struct {
		name string
		edit func(map[string]string)
		want string
	}{
		{"file is missing", func(f map[string]string) { delete(f, "commands/beehest-run.md") }, "no command file commands/beehest-run.md"},
		{"no description", func(f map[string]string) { f["commands/beehest-run.md"] = "```sh\nbeehest status\n```\n" }, "lacks description"},
		{"runs nothing", func(f map[string]string) { f["commands/beehest-run.md"] = "---\ndescription: d\n---\ntext\n" }, "runs no beehest command"},
		{"names a bad command", func(f map[string]string) { f["commands/beehest-run.md"] = strings.Replace(good, "status", "statuz", 1) }, "has no subcommand statuz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{}
			for _, action := range pluginActions {
				files["commands/beehest-"+action+".md"] = good
			}
			tc.edit(files)
			folder := fstest.MapFS{}
			for name, text := range files {
				folder[name] = &fstest.MapFile{Data: []byte(text)}
			}
			assert.Contains(t, strings.Join(opencodeProblems(folder, tree), "\n"), tc.want)
		})
	}
}
