package claude_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

// recorded is what a recording of the CLI says about subagents: the tools and the skills of the run, the subagents that started, and the token count.
type recorded struct {
	tools   []string
	skills  []string
	started int
	tokens  agent.Tokens
}

// readRecorded reads a recording of testdata, with the token count as the adapter reads it.
func readRecorded(t *testing.T, name string) recorded {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // a recording of testdata
	require.NoError(t, err)

	var out recorded

	for line := range strings.Lines(string(raw)) {
		var parsed struct {
			Subtype string   `json:"subtype"`
			Tools   []string `json:"tools"`
			Skills  []string `json:"skills"`
		}

		require.NoError(t, json.Unmarshal([]byte(line), &parsed))

		switch parsed.Subtype {
		case "init":
			out.tools, out.skills = parsed.Tools, parsed.Skills
		case "task_started":
			out.started++
		}

		out.tokens = out.tokens.Add(claude.New(nil).Calls(line).Usage)
	}

	return out
}

func TestRecorded_TheDeniedToolsAreTheOnesThatTheCLIOffersForASubagent(t *testing.T) {
	t.Parallel()

	denied := deniedTools(t, claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run", Write: []string{outputFile}}).Args)
	isDenied := func(tool string) bool { return slices.Contains(denied, tool) }

	on, off := readRecorded(t, "subagents-on.jsonl"), readRecorded(t, "subagents-off.jsonl")

	assert.True(t, slices.ContainsFunc(on.tools, isDenied), "the CLI offers a denied tool when nothing denies it")
	assert.Equal(t, 1, on.started)
	assert.False(t, slices.ContainsFunc(off.tools, isDenied), "the CLI offers none of them after --disallowedTools")
	assert.Zero(t, off.started)
}

func TestRecorded_EachTurnOfARunThatTakesMessagesHasNoSubagentTool(t *testing.T) {
	t.Parallel()

	denied := deniedTools(t, claude.New(nil).Plain(agent.LaunchInput{RunDir: "/run"}).Args)

	raw, err := os.ReadFile("testdata/talk-turns.jsonl")
	require.NoError(t, err)

	turns := 0

	for line := range strings.Lines(string(raw)) {
		var parsed struct {
			Subtype string   `json:"subtype"`
			Tools   []string `json:"tools"`
		}

		require.NoError(t, json.Unmarshal([]byte(line), &parsed))
		assert.NotEqual(t, "task_started", parsed.Subtype)

		if parsed.Subtype != "init" {
			continue
		}

		turns++

		assert.Contains(t, parsed.Tools, "Bash")
		assert.False(t, slices.ContainsFunc(parsed.Tools, func(tool string) bool { return slices.Contains(denied, tool) }), "turn %d", turns)
	}

	assert.Equal(t, 3, turns, "the CLI names its tools again for each message")
}

func TestRecorded_ASkillStartsASubagentWithTheToolsDeniedUnlessTheSkillsOfTheCLIAreOff(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 1, readRecorded(t, "subagents-fork.jsonl").started, "a skill with context: fork needs the refusal of the step")

	on, off := readRecorded(t, "subagents-code-review.jsonl"), readRecorded(t, "subagents-code-review-off.jsonl")

	assert.Equal(t, 1, on.started, "a skill of the CLI itself needs the variable")
	assert.Contains(t, on.skills, "code-review")
	assert.Zero(t, off.started)
	assert.NotContains(t, off.skills, "code-review")
}

func TestRecorded_ASubagentEditsAFileInARunThatMayNotSoTheProfileSaysIt(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("testdata/subagents-edit.jsonl")
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	edit := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, `"name":"Edit"`) })

	assert.Contains(t, lines[0], `"permissionMode":"default"`, "the mode of a run without the edit arguments")
	require.Positive(t, edit)
	assert.Contains(t, lines[edit], `"parent_tool_use_id":"toolu_subagent"`)
	assert.Contains(t, lines[edit+1], `"permission_decision":{"decision":"accept","source":"config","reason_type":"mode"}`)
	assert.True(t, claude.New(nil).Profile().SubagentsEdit)
}

func TestRecorded_TheTokenCountHoldsTheWorkOfTheSubagents(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Tokens{Input: 71555, CachedInput: 54134, Output: 487}, readRecorded(t, "subagents-on.jsonl").tokens)
	assert.Equal(t, agent.Tokens{Input: 22506, CachedInput: 10707, Output: 243}, readRecorded(t, "subagents-fork.jsonl").tokens, "the usage object of this run is all zeros")
}

func TestRecorded_ARunThatResumesASessionCountsItsOwnTokensOnly(t *testing.T) {
	t.Parallel()

	assert.Equal(t, agent.Tokens{Input: 15534, CachedInput: 14848, Output: 3}, readRecorded(t, "talk-resumed.jsonl").tokens, "the modelUsage of this run holds the tokens of the run before it")
}
