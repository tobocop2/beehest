package claude_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

// deniedTools returns the values of the one --disallowedTools flag of a launch.
func deniedTools(t *testing.T, args []string) []string {
	t.Helper()

	require.Equal(t, 1, countOf(args, "--disallowedTools"), "a second flag could replace the first one")

	rest := args[slices.Index(args, "--disallowedTools")+1:]

	return rest[:slices.IndexFunc(rest, func(arg string) bool { return len(arg) > 1 && arg[:2] == "--" })]
}

func TestLaunch_AStepThatMayStartNoSubagentHasOneListOfDeniedTools(t *testing.T) {
	t.Parallel()

	in := agent.LaunchInput{RunDir: "/run", Write: []string{outputFile}}
	may := in
	may.Subagents = true

	adapter := claude.New(nil)

	assert.Equal(t, []string{"Agent", "Task", "Workflow"}, deniedTools(t, adapter.Plain(in).Args))
	assert.Equal(t, []string{"WebFetch", "WebSearch", "Agent", "Task", "Workflow"}, deniedTools(t, adapter.Sandbox(plan(), in).Args))
	assert.NotContains(t, adapter.Plain(may).Args, "--disallowedTools")
	assert.Equal(t, []string{"WebFetch", "WebSearch"}, deniedTools(t, adapter.Sandbox(plan(), may).Args))
}

func TestLaunch_AStepThatMayStartNoSubagentTurnsTheSkillsOfTheCLIOff(t *testing.T) {
	t.Parallel()

	const off = "CLAUDE_CODE_DISABLE_BUNDLED_SKILLS"

	in, may := agent.LaunchInput{RunDir: "/run"}, agent.LaunchInput{RunDir: "/run", Subagents: true}
	adapter := claude.New(nil)

	assert.Equal(t, "1", adapter.Plain(in).Env[off])
	assert.Equal(t, "1", adapter.Sandbox(plan(), in).Env[off])
	assert.NotContains(t, adapter.Plain(may).Env, off)
	assert.NotContains(t, adapter.Sandbox(plan(), may).Env, off)
}

func TestLaunch_ASkillThatRunsInASubagentIsRefusedUnlessTheStepMayStartOne(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		text  string
		forks bool
	}{
		"fork":                            {"---\nname: s\ncontext: fork\n---\nDo it.\n", true},
		"quoted, with a comment":          {"---\ncontext: \"fork\" # alone\n---\n", true},
		"windows line ends and a mark":    {"\ufeff---\r\nname: s\r\ncontext: fork\r\n---\r\nDo it.\r\n", true},
		"spaces after the first fence":    {"--- \t\ncontext: fork\n---\n", true},
		"a longer first line":             {"---- \ncontext: fork\n---\n", false},
		"a line that is no YAML beside":   {"---\ndescription: Use when: a, b\ncontext: fork\n---\n", true},
		"no YAML and no fork":             {"---\ndescription: Use when: a, b\ncontext: main\n---\n", false},
		"another context":                 {"---\ncontext: main\n---\n", false},
		"no context":                      {"---\nname: s\n---\nDo it.\n", false},
		"the words in the text":           {"---\nname: s\n---\ncontext: fork\n", false},
		"a key inside another":            {"---\nmetadata:\n  context: fork\n---\n", false},
		"no frontmatter":                  {"context: fork\n", false},
		"a longer key in a broken header": {"---\ndescription: Use when: a\ncontexts: fork\n---\n", false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := filepath.Join(t.TempDir(), "forky")
			require.NoError(t, os.Mkdir(folder, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte(tc.text), 0o600))

			in := agent.LaunchInput{RunDir: "/run", Skills: []string{reviewSkillFolder, folder}}
			may := in
			may.Subagents = true

			adapter := claude.New(nil)

			for mode, refusal := range map[string]string{"plain": adapter.Plain(in).Refusal, "sandbox": adapter.Sandbox(plan(), in).Refusal} {
				if tc.forks {
					assert.Contains(t, refusal, "the skill forky runs in a subagent", mode)
					assert.Contains(t, refusal, "subagents = True", mode)
				} else {
					assert.Empty(t, refusal, mode)
				}
			}

			assert.Empty(t, adapter.Plain(may).Refusal)
			assert.Empty(t, adapter.Sandbox(plan(), may).Refusal)
		})
	}
}
