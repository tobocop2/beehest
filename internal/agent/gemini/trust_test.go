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

// skillLaunches returns the launches of a run with the work folder dir and the declared skill folders, with no sandbox and with one.
func skillLaunches(dir string, skills ...string) map[string]agent.Launch {
	in := agent.LaunchInput{RunDir: "/run", Dir: dir, Skills: skills, Subagents: true}

	return map[string]agent.Launch{"plain": gemini.New(noFile).Plain(in), "sandbox": sandboxed(in)}
}

// declaredSkill returns a skill folder with the given name whose skill file holds text.
func declaredSkill(t *testing.T, folder, text string) string {
	t.Helper()

	return filepath.Dir(put(t, filepath.Join(t.TempDir(), folder), "SKILL.md", text))
}

func TestLaunch_AWorkSkillWithTheNameOfADeclaredSkillIsRefused(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		file, text string
		refused    bool
	}{
		"the gemini folder":        {".gemini/skills/x/SKILL.md", skill("review"), true},
		"the agents folder":        {".agents/skills/x/SKILL.md", skill("review"), true},
		"at the top of the folder": {".gemini/skills/SKILL.md", skill("review"), true},
		"another case of the file": {".gemini/skills/x/skill.md", skill("review"), true},
		"another case of the name": {".gemini/skills/x/SKILL.md", skill("Review"), true},
		"the folder of the skill":  {".gemini/skills/x/SKILL.md", skill("folder-name"), true},
		"another name":             {".gemini/skills/review/SKILL.md", skill("other"), false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			file := put(t, dir, tc.file, tc.text)

			for kind, launch := range skillLaunches(dir, declaredSkill(t, "folder-name", skill("review"))) {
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

func TestLaunch_ACapitalIWithADotIsTheSameNameInLowerCase(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := put(t, dir, ".gemini/skills/x/SKILL.md", skill("\u0130nceleme"))

	for kind, launch := range skillLaunches(dir, declaredSkill(t, "review", skill("i\u0307nceleme"))) {
		assert.Contains(t, launch.Refusal, file, kind)
	}
}

func TestLaunch_ASkillWithAPlainHeadStartsBesideTheDeclaredSkill(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"the form that the note shows": "---\nname: my-skill\ndescription: d\n---\n",
		"a long folded description":    "---\nname: other\ndescription: >-\n  Use it when\n  a change: is \"ready\".\n\nallowed-tools: [Read, Bash]\nmetadata:\n  version: \"1.0\"\n---\nbody\n",
		"a colon in the description":   "---\nname: other\ndescription: Use: now\n---\n",
		"line ends of windows":         "---\r\nname: other\r\ndescription: d\r\n---\r\nbody\r\n",
		"accents":                      "---\nname: révision\ndescription: Vérifie les règles\n---\n",
		"combined accents":             "---\nname: re\u0301vision\ndescription: d\n---\n",
		"japanese":                     "---\nname: レビュー\ndescription: 変更を確認します。\n---\n",
		"emoji in the description":     "---\nname: ship\ndescription: \U0001F680 \u2764\uFE0F\n---\n",
		"a name of three words":        "---\nname: Ship it 2.0\ndescription: d\n---\n",
		"a name line in the body":      "---\nname: other\ndescription: d\n---\nname: review\n",
		"no line after the head":       "---\nname: other\ndescription: d\n---",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			put(t, dir, ".gemini/skills/x/SKILL.md", text)

			for kind, launch := range skillLaunches(dir, declaredSkill(t, "review", skill("review"))) {
				assert.Empty(t, launch.Refusal, kind)
			}
		})
	}
}

func TestLaunch_ADeclaredSkillNeedsAPlainHeadWhenTheWorkFolderHoldsASkill(t *testing.T) {
	t.Parallel()

	declared := declaredSkill(t, "review", skill(`"review"`))
	missing := filepath.Join(t.TempDir(), "missing")
	dir := t.TempDir()

	for kind, launch := range skillLaunches(dir, declared, missing) {
		assert.Empty(t, launch.Refusal, "%s: the work folder holds no skill", kind)
	}

	put(t, dir, ".gemini/skills/x/SKILL.md", skill("other"))

	for kind, launch := range skillLaunches(dir, declared) {
		assert.Contains(t, launch.Refusal, filepath.Join(declared, "SKILL.md"), kind)
		assert.Contains(t, launch.Refusal, `the line "name: my-skill"`, kind)
	}

	for kind, launch := range skillLaunches(dir, missing) {
		assert.Contains(t, launch.Refusal, filepath.Join(missing, "SKILL.md"), kind)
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

func TestLaunch_AWorkSkillWithNoPlainHeadIsRefused(t *testing.T) {
	t.Parallel()

	const file = ".gemini/skills/x/SKILL.md"

	for name, text := range map[string]string{
		"no head":                         "name: review\n",
		"a text before the head":          "\n" + skill("other"),
		"a space after the first line":    "--- \nname: other\ndescription: d\n---\n",
		"a byte order mark":               "\uFEFF" + skill("other"),
		"two byte order marks":            "\uFEFF\uFEFF" + skill("other"),
		"not UTF-8":                       "-\x00-\x00",
		"another key first":               "---\ndescription: d\nname: other\n---\n",
		"a tab line first":                "---\n\t\na: 1\rname: other\ndescription: d\n---\n",
		"a byte that is no UTF-8 first":   "---\nz: \xff\ra: 1\rname: other\ndescription: d\n---\n",
		"a merge key first":               "---\nb: &b\n  \"name\": other\n? !!merge\n: *b\ndescription: d\n---\n",
		"a list as the key":               "---\n[name]: other\ndescription: d\n---\n",
		"a line separator":                "---\na: 1 # c\u2028b: '\n\"name\": other\ndescription: d\n# '\n---",
		"a name in quotes":                skill(`"other"`),
		"a quoted name that goes on":      "---\nname: \"oth\\\n\n  er\"\ndescription: d\n---\n",
		"a replaced character":            skill("up/load"),
		"a byte order mark in the name":   skill("\ufeffother"),
		"an alias as the name":            skill("*x"),
		"a carriage return in the name":   skill("other\rx: 1"),
		"a space after the name":          skill("other "),
		"no name":                         skill(""),
		"a name that goes on":             "---\nname: other\n  word\ndescription: d\n---\n",
		"a name that goes on later":       "---\nname: other\n\n  word\ndescription: d\n---\n",
		"a second name line":              "---\nname: other\ndescription: d\nname: last\n---\n",
		"a second name line, other form":  "---\nname: other\ndescription: d\n\t NAME\t: last\n---\n",
		"a name line below another key":   "---\nname: other\nmetadata:\n  name: last\n---\n",
		"a head that does not end":        "---\nname: other\ndescription: d\n",
		"a head that ends in a long line": "---\nname: other\ndescription: d\n---x\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := put(t, dir, file, text)

			for kind, launch := range skillLaunches(dir, declaredSkill(t, "review", skill("review"))) {
				assert.Contains(t, launch.Refusal, path, kind)
				assert.Contains(t, launch.Refusal, `the line "name: my-skill"`, kind)
			}
		})
	}
}

func TestLaunch_AWorkSkillPathThatCannotBeCheckedIsRefused(t *testing.T) {
	t.Parallel()

	const spot = ".gemini/skills/x/SKILL.md"

	cases := map[string]struct {
		put     setup
		part    string
		refused bool
	}{
		"a pipe":                       {piped(spot), spot, true},
		"a link file":                  {linked(spot, "nowhere"), spot, true},
		"a link skill":                 {linked(".gemini/skills/x", "nowhere"), ".gemini/skills/x", true},
		"a link skills folder":         {linked(".agents/skills", ""), ".agents/skills", true},
		"a link agents folder":         {linked(".agents", ""), ".agents", true},
		"a folder that cannot be read": {unreadable(".gemini/skills"), ".gemini/skills", true},
		"a file that is too large":     {written(spot, skill("other")+strings.Repeat("a", 1<<20)), spot, true},
		"a pipe beside the skills":     {piped(".gemini/skills/notes"), spot, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			tc.put(t, dir)

			for kind, launch := range skillLaunches(dir, declaredSkill(t, "review", skill("review"))) {
				if tc.refused {
					assert.Contains(t, launch.Refusal, filepath.Join(dir, tc.part), kind)
				} else {
					assert.Empty(t, launch.Refusal, kind)
				}
			}
		})
	}
}
