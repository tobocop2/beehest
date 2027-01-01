package claude_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

const (
	afterStart = "2026-03-02T10:00:00.000Z"
	answerA    = `{"type":"assistant","timestamp":"` + afterStart + `","message":{"id":"a","model":"m","stop_reason":"tool_use","usage":{"input_tokens":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":4,"output_tokens":8}}}`
)

// transcript writes the lines as the transcript of the session "s" under a new config folder, and returns the folder.
func transcript(t *testing.T, lines ...string) string {
	t.Helper()

	config := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(config, "projects", "folder"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(config, "projects", "folder", "s.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600))

	return config
}

func start(t *testing.T) time.Time {
	t.Helper()

	at, err := time.Parse(time.RFC3339, "2026-03-02T09:00:00Z")
	require.NoError(t, err)

	return at
}

func TestAnswers_EachAnswerFromTheStartOnCountsOnce(t *testing.T) {
	t.Parallel()

	config := transcript(t,
		strings.NewReplacer(afterStart, "2026-03-02T08:00:00.000Z", `"a"`, `"old"`).Replace(answerA),
		answerA, answerA, strings.Replace(answerA, `"tool_use"`, "null", 1),
		`{"type":"assistant","timestamp":"`+afterStart+`","message":{"id":"own","model":"<synthetic>","usage":{"input_tokens":100}}}`)

	got := claude.New(nil).Profile().Answers(config, "s", start(t))

	assert.Equal(t, agent.Answers{Tokens: agent.Tokens{Input: 7, CachedInput: 4, Output: 8}, WriteSurcharge: 2, Model: "m", Found: true, Whole: true}, got)
}

func TestAnswers_ACountThatCanLeaveOutWorkIsNotWhole(t *testing.T) {
	t.Parallel()

	// Each line but the last case stands before an answer with an end, so only the line itself can leave the count not whole.
	for name, line := range map[string]string{
		"a_message_that_waits":  `{"type":"user","timestamp":"` + afterStart + `"}`,
		"an_answer_with_no_end": `{"type":"assistant","timestamp":"` + afterStart + `","message":{"id":"b","model":"m","stop_reason":null,"usage":{}}}`,
		"a_cut_line":            `{"type":"assist`,
		"a_second_model":        `{"type":"assistant","timestamp":"` + afterStart + `","message":{"id":"b","model":"big","stop_reason":"end_turn","usage":{}}}`,
		"a_subagent_answer":     `{"type":"assistant","isSidechain":true,"timestamp":"` + afterStart + `","message":{"id":"s","model":"m","stop_reason":"end_turn"}}`,
		"a_summary_message":     `{"type":"user","isCompactSummary":true,"timestamp":"` + afterStart + `"}`,
		"a_summary_boundary":    `{"type":"system","subtype":"compact_boundary","timestamp":"` + afterStart + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lines := []string{line, answerA}
			if name == "a_message_that_waits" {
				lines = []string{answerA, line}
			}

			got := claude.New(nil).Profile().Answers(transcript(t, lines...), "s", start(t))

			assert.True(t, got.Found)
			assert.False(t, got.Whole)
		})
	}
}

func TestAnswers_ASubagentThatWroteSinceTheStartLeavesTheCountNotWhole(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		age   time.Duration
		whole bool
	}{"written_after_the_start": {0, false}, "written_before_the_start": {48 * time.Hour, true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			config := transcript(t, answerA)
			sub := filepath.Join(config, "projects", "folder", "s", "subagents", "one.jsonl")
			require.NoError(t, os.MkdirAll(filepath.Dir(sub), 0o700))
			require.NoError(t, os.WriteFile(sub, []byte("{}\n"), 0o600))

			written := start(t).Add(time.Hour - c.age)
			require.NoError(t, os.Chtimes(sub, written, written))

			assert.Equal(t, c.whole, claude.New(nil).Profile().Answers(config, "s", start(t)).Whole)
		})
	}
}

func TestAnswers_NoTranscriptGivesNoCount(t *testing.T) {
	t.Parallel()

	config := transcript(t, answerA)
	require.NoError(t, os.MkdirAll(filepath.Join(config, "projects", "folder", "dir.jsonl"), 0o700))

	for _, session := range []string{"", ".", "..", "../folder/s", "other", "dir"} {
		got := claude.New(nil).Profile().Answers(config, session, start(t))

		assert.Equal(t, agent.Answers{}, got, "session %q", session)
	}

	assert.Equal(t, agent.Answers{}, claude.New(nil).Profile().Answers(t.TempDir(), "s", start(t)))

	old := transcript(t, strings.Replace(answerA, afterStart, "2026-03-02T08:00:00.000Z", 1))

	assert.Equal(t, agent.Answers{}, claude.New(nil).Profile().Answers(old, "s", start(t)), "no answer since the start is no whole count of zero")
}
