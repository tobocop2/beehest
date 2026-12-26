package gemini_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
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

	for _, name := range []string{".gemini/settings.json", ".gemini/agents/helper.md"} {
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
