package codex_test

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/codex"
)

// fixtureLines returns the lines of a file in testdata.
func fixtureLines(t *testing.T, name string) []string {
	t.Helper()

	raw, err := fs.ReadFile(os.DirFS("testdata"), name)
	require.NoError(t, err)

	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

// total is what the caller learns from a whole stream.
type total struct {
	session, text string
	shell         []agent.Call
	usage         agent.Tokens
	results       int
	failed        string
	invalid       int
}

func read(t *testing.T, lines []string) total {
	t.Helper()

	var got total

	adapter := codex.New()

	for _, line := range lines {
		if session, text := adapter.Line(line); session != "" || text != "" {
			got.session, got.text = cmpOr(got.session, session), cmpOr(got.text, text)
		}

		seen := adapter.Calls(line)
		got.shell = append(got.shell, seen.Shell...)

		if seen.Result {
			got.results++
		}

		if seen.Counted {
			got.usage = seen.Usage
		}

		got.failed += seen.Failed

		if seen.Invalid {
			got.invalid++
		}
	}

	return got
}

// cmpOr returns the new value when it is not empty, else the old one.
func cmpOr(old, next string) string {
	if next != "" {
		return next
	}

	return old
}

func TestStream_ARecordedShellCallRunGivesTheThreadTheCallTheAnswerAndTheTotalTokens(t *testing.T) {
	t.Parallel()

	got := read(t, fixtureLines(t, "RECORDED-shell.jsonl"))

	assert.Equal(t, "01a235ae-c712-7553-9077-05d487f75711", got.session)
	assert.Equal(t, "Done.", got.text)
	assert.Equal(t, []agent.Call{{ID: "item_1", Text: "/usr/bin/bash -lc 'echo hello-from-fake'"}}, got.shell, "one call, from the started line only")
	assert.Equal(t, agent.Tokens{Input: 20, Output: 10}, got.usage)
	assert.Equal(t, 1, got.results)
	assert.Empty(t, got.failed, "the warning item of the stream is not a failure")
	assert.Zero(t, got.invalid)
}

func TestStream_ARecordedRunWithABlockedCallHasNoCallAndNoRefusal(t *testing.T) {
	t.Parallel()

	got := read(t, fixtureLines(t, "RECORDED-refused.jsonl"))

	assert.Empty(t, got.shell)
	assert.Equal(t, "Stopped.", got.text)

	for _, line := range fixtureLines(t, "RECORDED-refused.jsonl") {
		assert.Empty(t, codex.New().Calls(line).Refused)
	}
}

func TestStream_ARecordedResumeKeepsTheThreadAndTheTotalOfTheThreadGrows(t *testing.T) {
	t.Parallel()

	first := read(t, fixtureLines(t, "RECORDED-resume1.jsonl"))
	second := read(t, fixtureLines(t, "RECORDED-resume2.jsonl"))

	assert.Equal(t, first.session, second.session)
	assert.Equal(t, agent.Tokens{Input: 20, Output: 10}, first.usage)
	assert.Equal(t, agent.Tokens{Input: 30, Output: 15}, second.usage)
	assert.Empty(t, second.shell)
}

func TestCalls_AResumedRunReportsTheTokensOfTheWholeThreadAsTheTotal(t *testing.T) {
	t.Parallel()

	lines := fixtureLines(t, "RECORDED-resume2.jsonl")
	got := codex.New().Calls(lines[len(lines)-1])

	assert.True(t, got.Thread, "the figure is the total of the thread, which includes the first run")
	assert.Equal(t, agent.Tokens{Input: 30, Output: 15}, got.Usage)
}

func TestStream_ARecordedSandboxRunCountsEachStartedCallAndSkipsTheOnesTheSandboxDenied(t *testing.T) {
	t.Parallel()

	got := read(t, fixtureLines(t, "RECORDED-sandbox.jsonl"))

	require.Len(t, got.shell, 2)
	assert.Equal(t, "item_2", got.shell[1].ID)
	assert.Contains(t, got.shell[1].Text, "curl")
	assert.Empty(t, got.failed, "a failed command is not a failed run")
}

func TestCalls_ReadsEachEventByItsType(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		line string
		want agent.Seen
	}{
		"started_command": {
			`{"type":"item.started","item":{"id":"item_3","type":"command_execution","command":"ls","status":"in_progress"}}`,
			agent.Seen{Shell: []agent.Call{{ID: "item_3", Text: "ls"}}, Said: []agent.Said{{Call: true, Text: "Bash: ls"}}},
		},
		"completed_command":    {`{"type":"item.completed","item":{"id":"item_3","type":"command_execution","command":"ls","status":"completed"}}`, agent.Seen{}},
		"started_message":      {`{"type":"item.started","item":{"id":"i","type":"agent_message","text":"x"}}`, agent.Seen{}},
		"completed_message":    {`{"type":"item.completed","item":{"id":"i","type":"agent_message","text":"hi"}}`, agent.Seen{Said: []agent.Said{{Text: "hi"}}}},
		"completed_empty_text": {`{"type":"item.completed","item":{"id":"i","type":"agent_message","text":""}}`, agent.Seen{}},
		"completed_warning":    {`{"type":"item.completed","item":{"id":"i","type":"error","message":"warn"}}`, agent.Seen{}},
		"turn_started":         {`{"type":"turn.started"}`, agent.Seen{}},
		"thread_started":       {`{"type":"thread.started","thread_id":"t"}`, agent.Seen{}},
		"error_event":          {`{"type":"error","message":"stream disconnected"}`, agent.Seen{}},
		"unknown_type":         {`{"type":"future.event"}`, agent.Seen{}},
		"turn_completed": {
			`{"type":"turn.completed","usage":{"input_tokens":1200,"cached_input_tokens":800,"output_tokens":90,"reasoning_output_tokens":30}}`,
			agent.Seen{Result: true, Counted: true, Total: true, Thread: true, Usage: agent.Tokens{Input: 1200, CachedInput: 800, Output: 90, Reasoning: 30}},
		},
		"turn_completed_negative": {
			`{"type":"turn.completed","usage":{"input_tokens":-1,"cached_input_tokens":-1,"output_tokens":-1,"reasoning_output_tokens":-1}}`,
			agent.Seen{Result: true, Counted: true, Total: true, Thread: true},
		},
		"turn_completed_no_usage": {`{"type":"turn.completed"}`, agent.Seen{Result: true}},
		"turn_failed":             {`{"type":"turn.failed","error":{"message":"stream disconnected"}}`, agent.Seen{Result: true, Failed: "stream disconnected"}},
		"turn_failed_no_message":  {`{"type":"turn.failed"}`, agent.Seen{Result: true, Failed: "the turn failed"}},
		"empty_line":              {"", agent.Seen{}},
		"blank_line":              {"  \t", agent.Seen{}},
		"not_json":                {"not json", agent.Seen{Invalid: true}},
	}

	for name, c := range cases {
		assert.Equal(t, c.want, codex.New().Calls(c.line), name)
	}
}

func TestLine_ReadsTheThreadIdAndTheFinishedAgentMessageOnly(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ line, session, text string }{
		"thread_started": {`{"type":"thread.started","thread_id":"t1"}`, "t1", ""},
		"message":        {`{"type":"item.completed","item":{"type":"agent_message","text":"Done."}}`, "", "Done."},
		"started":        {`{"type":"item.started","item":{"type":"agent_message","text":"Done."}}`, "", ""},
		"command":        {`{"type":"item.completed","item":{"type":"command_execution","command":"ls"}}`, "", ""},
		"not_json":       {"not json", "", ""},
	}

	for name, c := range cases {
		session, text := codex.New().Line(c.line)

		assert.Equal(t, c.session, session, name)
		assert.Equal(t, c.text, text, name)
	}
}

func TestCalls_ATurnThatFailedEndsTheRunWithAFailure(t *testing.T) {
	t.Parallel()

	got := read(t, []string{
		`{"type":"thread.started","thread_id":"t"}`,
		`{"type":"error","message":"stream disconnected before completion"}`,
		`{"type":"turn.failed","error":{"message":"stream disconnected before completion"}}`,
	})

	assert.Equal(t, 1, got.results)
	assert.Equal(t, "stream disconnected before completion", got.failed)
}
