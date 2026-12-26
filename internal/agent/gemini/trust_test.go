package gemini_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/exectest"
)

// put writes a file below dir with its folders, and returns its path.
func put(t *testing.T, dir, name, text string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))

	return path
}

func sandboxed(in agent.LaunchInput) agent.Launch {
	in.Subagents = true

	return gemini.New(noFile).Sandbox(agent.SandboxPlan{Temp: "/state/temp"}, in)
}

func TestSandbox_TheWorkFolderIsTrustedAndTheRunGetsTheLoginMethodAlone(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ own, want string }{
		"a method":         {`{"security":{"auth":{"selectedType":"oauth-personal","other":1}},"hooks":{"a":1}}`, `{"security":{"auth":{"selectedType":"oauth-personal"}}}`},
		"with comments":    {"// mine\n{/* a\nb */\"ui\":{\"url\":\"http://x//y\"},\"security\":{\"auth\":{\"selectedType\":\"gemini-api-key\"}}}", `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`},
		"no method":        {`{"hooks":{}}`, ""},
		"no settings file": {"", ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			config := t.TempDir()
			if tc.own != "" {
				put(t, config, ".gemini/settings.json", tc.own)
			}

			launch := sandboxed(agent.LaunchInput{RunDir: "/run", Dir: t.TempDir(), ConfigDir: config})

			assert.Empty(t, launch.Refusal)
			assert.Equal(t, "true", launch.Env["GEMINI_CLI_TRUST_WORKSPACE"])

			if tc.want == "" {
				assert.Empty(t, launch.LoginFiles)
			} else {
				assert.JSONEq(t, tc.want, launch.LoginFiles[".gemini/settings.json"])
				assert.Len(t, launch.LoginFiles, 1)
			}
		})
	}
}

func TestSandbox_SettingsOfTheRunnerThatCannotBeReadAreRefused(t *testing.T) {
	t.Parallel()

	config := t.TempDir()
	file := put(t, config, ".gemini/settings.json", "not json")

	assert.Contains(t, sandboxed(agent.LaunchInput{Dir: t.TempDir(), ConfigDir: config}).Refusal, file)
}

func TestPlain_TheWorkFolderIsNotTrustedByBeehest(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	put(t, dir, ".gemini/settings.json", "{}")

	launch := gemini.New(noFile).Plain(agent.LaunchInput{Dir: dir, Subagents: true})

	assert.Equal(t, agent.Launch{}, launch)
}

func TestSandbox_AWorkFolderWithAConfigurationOfGeminiIsRefused(t *testing.T) {
	t.Parallel()

	for _, name := range []string{".gemini/settings.json", ".gemini/agents/helper.md", ".gemini/commands/review.toml"} {
		dir := t.TempDir()
		put(t, dir, name, "{}")

		launch := sandboxed(agent.LaunchInput{Dir: dir})

		assert.Contains(t, launch.Refusal, filepath.Join(dir, ".gemini"), name)
		assert.Contains(t, launch.Refusal, "The step did not start.", name)
		assert.Empty(t, launch.Env, name)
	}

	other := t.TempDir()
	put(t, other, ".gemini/notes.md", "")
	put(t, other, "GEMINI.md", "")

	assert.Empty(t, sandboxed(agent.LaunchInput{Dir: other}).Refusal, "other files of the folder stay")
}

func skill(name string) string { return "---\nname: " + name + "\ndescription: d\n---\nbody\n" }

func TestLaunch_AWorkSkillWithTheNameOfADeclaredSkillIsRefused(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		file, text string
		refused    bool
	}{
		"the gemini folder":          {".gemini/skills/x/SKILL.md", skill("review"), true},
		"the agents folder":          {".agents/skills/x/SKILL.md", skill("review"), true},
		"at the top of the folder":   {".gemini/skills/SKILL.md", skill("review"), true},
		"another case of the file":   {".gemini/skills/x/skill.md", skill("review"), true},
		"the name in quotes":         {".gemini/skills/x/SKILL.md", skill(`"review"`), true},
		"front matter that is wrong": {".gemini/skills/x/SKILL.md", "---\nname: review\n: [\n---\n", true},
		"a byte order mark":          {".gemini/skills/x/SKILL.md", "\uFEFF" + skill("review"), true},
		"not UTF-8":                  {".gemini/skills/x/SKILL.md", "-\x00-\x00", true},
		"the folder of the skill":    {".gemini/skills/x/SKILL.md", skill("folder-name"), true},
		"a replaced character":       {".gemini/skills/x/SKILL.md", skill("up/load"), true},
		"another name":               {".gemini/skills/review/SKILL.md", skill("other"), false},
		"no front matter":            {".gemini/skills/x/SKILL.md", "name: review\n", false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			declared := filepath.Join(t.TempDir(), "folder-name")
			put(t, declared, "SKILL.md", skill("review"))

			slashed := filepath.Join(t.TempDir(), "up")
			put(t, slashed, "SKILL.md", skill("up:load"))

			dir := t.TempDir()
			file := put(t, dir, tc.file, tc.text)
			in := agent.LaunchInput{RunDir: "/run", Dir: dir, Skills: []string{declared, slashed}, Subagents: true}

			for kind, launch := range map[string]agent.Launch{"plain": gemini.New(noFile).Plain(in), "sandbox": sandboxed(in)} {
				if tc.refused {
					assert.Contains(t, launch.Refusal, file, kind)
					assert.Empty(t, launch.Args, kind)
				} else {
					assert.Empty(t, launch.Refusal, kind)
				}
			}
		})
	}
}

func TestLaunch_AFileInASkillsFolderOfTheWorkFolderIsNoSkill(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".gemini", "skills"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gemini", "skills", "README.md"), []byte("notes\n"), 0o600))

	in := agent.LaunchInput{Dir: dir, RunDir: t.TempDir(), Skills: []string{filepath.Join(t.TempDir(), "review")}, Edits: true, Subagents: true}

	assert.Empty(t, gemini.New(noFile).Plain(in).Refusal)
}

func link(t *testing.T, dir, name, target string) {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.Symlink(target, path))
}

func pipe(t *testing.T, dir, name string) {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, syscall.Mkfifo(path, 0o600))
}

// setup puts one thing into the work folder dir.
type setup func(t *testing.T, dir string)

// linked puts a link at name. An empty target is a folder of the test.
func linked(name, target string) setup {
	return func(t *testing.T, dir string) {
		t.Helper()

		if target == "" {
			target = t.TempDir()
		}

		link(t, dir, name, target)
	}
}

// unreadable makes a folder at name that nobody can list.
func unreadable(name string) setup {
	return func(t *testing.T, dir string) {
		t.Helper()

		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(path, 0o700))
		require.NoError(t, os.Chmod(path, 0o000))
		t.Cleanup(func() { assert.NoError(t, exectest.ChmodFolder(path, 0o700)) })
	}
}

func piped(name string) setup {
	return func(t *testing.T, dir string) {
		t.Helper()
		pipe(t, dir, name)
	}
}

func written(name, text string) setup {
	return func(t *testing.T, dir string) {
		t.Helper()
		put(t, dir, name, text)
	}
}

func TestSandbox_AWorkFolderWithAPathThatCannotBeCheckedIsRefused(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		put  setup
		part string
	}{
		"settings that are a link to no file": {linked(".gemini/settings.json", "nowhere"), ".gemini/settings.json"},
		"a settings folder that is a link":    {linked(".gemini", ""), ".gemini"},
		"a file with the name of the folder":  {written(".gemini", "x"), ".gemini"},
		"a variables file that is a link":     {linked(".env", "nowhere"), ".env"},
		"a variables file of gemini, a link":  {linked(".gemini/.env", "nowhere"), ".gemini/.env"},
		"a variables file that is a pipe":     {piped(".env"), ".env"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			tc.put(t, dir)

			assert.Contains(t, sandboxed(agent.LaunchInput{RunDir: "/run", Dir: dir}).Refusal, filepath.Join(dir, tc.part)+" ")
		})
	}
}

func TestSandbox_APlainVariablesFileAndAFolderOfThatNameStart(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	put(t, dir, ".env/bin/activate", "x")
	put(t, dir, ".gemini/.env", "A=1")

	assert.Empty(t, sandboxed(agent.LaunchInput{RunDir: "/run", Dir: dir}).Refusal)
}

func TestLaunch_AWorkSkillThatCannotBeDecidedIsRefused(t *testing.T) {
	t.Parallel()

	const spot = ".gemini/skills/x/SKILL.md"

	cases := map[string]struct {
		put     setup
		part    string
		refused bool
	}{
		"a space after the first line": {written(spot, "--- \nname: review\ndescription: d\n---\n"), spot, true},
		"a quoted key in no YAML":      {written(spot, "---\nname: other\n\"name\": review\n[a]: b\n---\n"), spot, true},
		"an alias name in no YAML":     {written(spot, "---\nname: *x\na: b: c\n---\n"), spot, true},
		"a head that does not end":     {written(spot, "---\nname: other\n"), spot, true},
		"a line separator":             {written(spot, "---\na: 1 # c\u2028b: '\n\"name\": review\ndescription: d\n# '\n---"), spot, true},
		"a paragraph separator":        {written(spot, "---\na: 1 # c\u2029b: '\n\"name\": review\ndescription: d\n# '\n---"), spot, true},
		"a next line character":        {written(spot, "---\na: 1 # c\u0085b: '\n\"name\": review\ndescription: d\n# '\n---"), spot, true},
		"a byte order mark in a name":  {written(spot, "---\nname: \ufeffreview\ndescription: d\n...\nx: 1\n---"), spot, true},
		"a pipe":                       {piped(spot), spot, true},
		"a link file":                  {linked(spot, "nowhere"), spot, true},
		"a link skill":                 {linked(".gemini/skills/x", "nowhere"), ".gemini/skills/x", true},
		"a link skills folder":         {linked(".agents/skills", ""), ".agents/skills", true},
		"a link agents folder":         {linked(".agents", ""), ".agents", true},
		"a folder that cannot be read": {unreadable(".gemini/skills"), ".gemini/skills", true},
		"a file that is too large":     {written(spot, strings.Repeat("a", 1<<20+1)), spot, true},
		"plain lines in no YAML":       {written(spot, "---\nname: other\ndescription: Use: now\n---\n"), spot, false},
		"a pipe beside the skills":     {piped(".gemini/skills/notes"), spot, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			declared := filepath.Join(t.TempDir(), "review")
			put(t, declared, "SKILL.md", skill("review"))

			dir := t.TempDir()
			tc.put(t, dir)
			in := agent.LaunchInput{RunDir: "/run", Dir: dir, Skills: []string{declared}, Subagents: true}

			for kind, launch := range map[string]agent.Launch{"plain": gemini.New(noFile).Plain(in), "sandbox": sandboxed(in)} {
				if tc.refused {
					assert.Contains(t, launch.Refusal, filepath.Join(dir, tc.part), kind)
				} else {
					assert.Empty(t, launch.Refusal, kind)
				}
			}
		})
	}
}
