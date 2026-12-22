package gemini_test

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
)

// fixtureLines returns the lines of a file in testdata.
func fixtureLines(t *testing.T, name string) []string {
	t.Helper()

	raw, err := fs.ReadFile(os.DirFS("testdata"), name)
	require.NoError(t, err)

	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

const sessionID = "7c1d3f0e-52a4-4b7e-9a31-0f6f0d1c2b44"

func TestLine_ReadsTheSessionFromInitAndTheWholeLastMessage(t *testing.T) {
	t.Parallel()

	adapter := gemini.New(noFile)

	var session, text string

	for _, line := range fixtureLines(t, "ok.jsonl") {
		s, m := adapter.Line(line)
		if s != "" {
			session = s
		}

		if m != "" {
			text = m
		}
	}

	assert.Equal(t, sessionID, session)
	assert.Equal(t, "Done.", text, "Gemini sends a message as chunks, and the caller keeps the last text")
}

func TestLine_TheTextGrowsWithEachChunkOfAMessage(t *testing.T) {
	t.Parallel()

	adapter := gemini.New(noFile)
	lines := fixtureLines(t, "ok.jsonl")

	_, first := adapter.Line(lines[2])
	_, second := adapter.Line(lines[3])

	assert.Equal(t, "Working", first)
	assert.Equal(t, "Working on it.", second)
}

func TestLine_ALineThatIsNotAChunkReplacesTheTextAndAnInitLineStartsANewMessage(t *testing.T) {
	t.Parallel()

	adapter := gemini.New(noFile)
	_, _ = adapter.Line(`{"type":"message","role":"assistant","content":"one","delta":true}`)

	_, whole := adapter.Line(`{"type":"message","role":"assistant","content":"two"}`)
	assert.Equal(t, "two", whole, "a message that is not a chunk replaces the text")

	_, _ = adapter.Line(`{"type":"init","session_id":"s"}`)

	_, fresh := adapter.Line(`{"type":"message","role":"assistant","content":"three","delta":true}`)
	assert.Equal(t, "three", fresh, "an init line starts a new message")
}

func TestLine_AToolCallStartsANewMessage(t *testing.T) {
	t.Parallel()

	adapter := gemini.New(noFile)
	_, _ = adapter.Line(`{"type":"message","role":"assistant","content":"before","delta":true}`)

	session, text := adapter.Line(`{"type":"tool_use","tool_name":"run_shell_command","tool_id":"a","parameters":{"command":"ls"}}`)
	assert.Empty(t, session)
	assert.Empty(t, text)

	_, after := adapter.Line(`{"type":"message","role":"assistant","content":"after","delta":true}`)
	assert.Equal(t, "after", after)
}

func TestLine_IgnoresTheMessageOfTheUserAnOtherLineAndTextThatIsNotJSON(t *testing.T) {
	t.Parallel()

	for name, line := range map[string]string{
		"user_message":   `{"type":"message","role":"user","content":"list the files"}`,
		"result_line":    `{"type":"result","status":"success"}`,
		"not_json":       "not json",
		"empty_line":     "",
		"unknown_type":   `{"type":"other"}`,
		"warning_report": `{"type":"error","severity":"warning","message":"x"}`,
	} {
		session, text := gemini.New(noFile).Line(line)

		assert.Empty(t, session, name)
		assert.Empty(t, text, name)
	}
}

func TestLine_TwoAdaptersShareNoText(t *testing.T) {
	t.Parallel()

	first, second := gemini.New(noFile), gemini.New(noFile)
	_, _ = first.Line(`{"type":"message","role":"assistant","content":"first","delta":true}`)

	_, text := second.Line(`{"type":"message","role":"assistant","content":"second","delta":true}`)

	assert.Equal(t, "second", text)
}

func TestCalls_ReadTheShellCallTheTokensAndTheResultLine(t *testing.T) {
	t.Parallel()

	adapter := gemini.New(noFile)
	lines := fixtureLines(t, "ok.jsonl")

	use := adapter.Calls(lines[4])
	require.Len(t, use.Shell, 1)
	assert.Equal(t, agent.Call{ID: "run_shell_command-1700000000-1", Text: "ls"}, use.Shell[0])
	assert.Equal(t, []agent.Said{{Call: true, Text: "run_shell_command: ls"}}, use.Said)

	done := adapter.Calls(lines[5])
	assert.Empty(t, done.Shell, "the result of a call is not a second call")
	assert.Equal(t, []string{"run_shell_command-1700000000-1"}, done.Succeeded)

	final := adapter.Calls(lines[8])
	assert.True(t, final.Result)
	assert.Empty(t, final.Failed)
	assert.Equal(t, agent.Tokens{Input: 1200, CachedInput: 800, Output: 90}, final.Usage)
	assert.True(t, final.Counted)
	assert.True(t, final.Total)
	assert.False(t, final.Thread, "the tokens are those of this process, not of the session")
	assert.Zero(t, final.Cost)
	assert.False(t, final.Priced)
}

func TestCalls_AToolOtherThanTheShellIsNoShellCallAndHasACallLine(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ line, said string }{
		"file_tool": {`{"type":"tool_use","tool_name":"write_file","tool_id":"w","parameters":{"file_path":"a.txt"}}`, "write_file: a.txt"},
		"no_target": {`{"type":"tool_use","tool_name":"list","tool_id":"l","parameters":{}}`, "list: "},
	} {
		seen := gemini.New(noFile).Calls(tc.line)

		assert.Empty(t, seen.Shell, name)
		assert.Equal(t, []agent.Said{{Call: true, Text: tc.said}}, seen.Said, name)
	}
}

func TestCalls_ARefusedCallIsInRefusedAndStillCounts(t *testing.T) {
	t.Parallel()

	adapter := gemini.New(noFile)
	lines := fixtureLines(t, "refused.jsonl")

	assert.Len(t, adapter.Calls(lines[1]).Shell, 1, "the call that a hook refused is a shell call")

	result := adapter.Calls(lines[2])
	assert.Equal(t, []string{"run_shell_command-1700000000-2"}, result.Refused)
	assert.Empty(t, result.Succeeded)
}

func TestCalls_AnErrorOfAnotherTypeIsNeitherRefusedNorSucceeded(t *testing.T) {
	t.Parallel()

	seen := gemini.New(noFile).Calls(`{"type":"tool_result","tool_id":"a","status":"error","error":{"type":"execution_failed","message":"x"}}`)

	assert.Empty(t, seen.Refused)
	assert.Empty(t, seen.Succeeded)
}

func TestCalls_AResultWithStatusErrorIsAFailedResult(t *testing.T) {
	t.Parallel()

	lines := fixtureLines(t, "failed.jsonl")

	failed := gemini.New(noFile).Calls(lines[2])
	assert.True(t, failed.Result)
	assert.Equal(t, "quota exhausted", failed.Failed)

	warning := gemini.New(noFile).Calls(lines[1])
	assert.False(t, warning.Result, "an error line of severity warning does not end the run")
	assert.False(t, warning.Invalid)

	bare := gemini.New(noFile).Calls(`{"type":"result","status":"error"}`)
	assert.True(t, bare.Result)
	assert.Equal(t, "the run failed", bare.Failed)
}

func TestCalls_AResultWithNoStatsCountsNoTokens(t *testing.T) {
	t.Parallel()

	seen := gemini.New(noFile).Calls(`{"type":"result","status":"success"}`)

	assert.True(t, seen.Result)
	assert.False(t, seen.Counted)
	assert.Zero(t, seen.Usage)
}

func TestCalls_ANegativeTokenCountIsZero(t *testing.T) {
	t.Parallel()

	seen := gemini.New(noFile).Calls(`{"type":"result","status":"success","stats":{"input_tokens":-1,"cached":-2,"output_tokens":-3}}`)

	assert.True(t, seen.Counted)
	assert.Zero(t, seen.Usage)
}

func TestCalls_ALineThatIsNotJSONIsInvalidAndABlankLineIsNot(t *testing.T) {
	t.Parallel()

	assert.True(t, gemini.New(noFile).Calls("not json").Invalid)
	assert.False(t, gemini.New(noFile).Calls("").Invalid)
	assert.False(t, gemini.New(noFile).Calls("   ").Invalid)
	assert.Equal(t, agent.Seen{}, gemini.New(noFile).Calls(`{"type":"init","session_id":"s"}`))
}
