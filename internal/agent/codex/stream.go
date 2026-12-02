package codex

import (
	"cmp"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	streamCommand    = "the codex output"
	threadStarted    = "thread.started"
	itemStarted      = "item.started"
	itemCompleted    = "item.completed"
	turnCompleted    = "turn.completed"
	turnFailed       = "turn.failed"
	messageItem      = "agent_message"
	commandItem      = "command_execution"
	failedNoReason   = "the turn failed"
	sayCommandPrefix = shellTool + ": "
)

// streamLine is one line of `codex exec --json`.
type streamLine struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
	Item     item   `json:"item"`
	Usage    *usage `json:"usage"`
	Error    struct {
		Message string `json:"message"`
	} `json:"error"`
}

// item is the part of an item event that the adapter reads: an agent message has Text, a command execution has Command.
type item struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Text    string `json:"text"`
	Command string `json:"command"`
}

// usage is the token count of turn.completed. Codex reports the total of the thread, so it includes the runs of the thread before this one, and its input count holds the cached tokens.
// The stream holds no count for one run, so the caller takes the thread total that the previous run of the session ended with away from it (Seen.Thread).
type usage struct {
	Input     int64 `json:"input_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Output    int64 `json:"output_tokens"`
	Reasoning int64 `json:"reasoning_output_tokens"`
}

// Line reads the thread id of a thread.started line and the text of a finished agent message. The caller keeps the last text, which is the answer of the run.
func (Adapter) Line(line string) (string, string) {
	parsed, err := model.Decode[streamLine](streamCommand, line)
	if err != nil {
		return "", ""
	}

	switch {
	case parsed.Type == threadStarted:
		return parsed.ThreadID, ""
	case parsed.Type == itemCompleted && parsed.Item.Type == messageItem:
		return "", parsed.Item.Text
	}

	return "", ""
}

// Calls reads one line of the output.
// A started command_execution item is a shell call, counted once: the completed line of the same item is not a second call. A call that the sandbox denies
// or that the hook blocks has no item, so it is not counted and Refused stays empty.
// turn.completed ends the run with the tokens of the thread so far (Total). It carries no dollars. turn.failed ends the run and sets Failed.
// An item of the type error is a warning of Codex, not a failure. A line that is not valid JSON is Invalid.
func (Adapter) Calls(line string) agent.Seen {
	if strings.TrimSpace(line) == "" {
		return agent.Seen{}
	}

	parsed, err := model.Decode[streamLine](streamCommand, line)
	if err != nil {
		return agent.Seen{Invalid: true}
	}

	return seenOf(parsed)
}

// seenOf returns what one decoded line holds, by its type.
func seenOf(parsed streamLine) agent.Seen {
	switch parsed.Type {
	case itemStarted:
		return startedSeen(parsed.Item)
	case itemCompleted:
		return completedSeen(parsed.Item)
	case turnCompleted:
		return completeSeen(parsed.Usage)
	case turnFailed:
		return agent.Seen{Result: true, Failed: cmp.Or(parsed.Error.Message, failedNoReason)}
	}

	return agent.Seen{}
}

// startedSeen is the shell call of a started command item, and nothing for another item.
func startedSeen(it item) agent.Seen {
	if it.Type != commandItem {
		return agent.Seen{}
	}

	return agent.Seen{
		Shell: []agent.Call{{ID: it.ID, Text: it.Command}},
		Said:  []agent.Said{{Call: true, Text: sayCommandPrefix + it.Command}},
	}
}

// completedSeen is the message of a finished agent message item, and nothing for another item.
func completedSeen(it item) agent.Seen {
	if it.Type != messageItem || it.Text == "" {
		return agent.Seen{}
	}

	return agent.Seen{Said: []agent.Said{{Text: it.Text}}}
}

// completeSeen is the result line of a turn: the tokens of the thread, which replace the sum of the earlier lines and are the thread total.
func completeSeen(u *usage) agent.Seen {
	seen := agent.Seen{Result: true}

	if u != nil {
		seen.Usage = agent.Tokens{Input: max(u.Input, 0), CachedInput: max(u.Cached, 0), Output: max(u.Output, 0), Reasoning: max(u.Reasoning, 0)}
		seen.Counted, seen.Total, seen.Thread = true, true, true
	}

	return seen
}
