package gemini

import (
	"cmp"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	streamCommand = "the gemini output"
	initType      = "init"
	messageType   = "message"
	toolUseType   = "tool_use"
	resultType    = "tool_result"
	finalType     = "result"
	assistantRole = "assistant"
	successStatus = "success"
	errorStatus   = "error"
	// refusedError is the error type of a tool call that a hook refused.
	refusedError   = "policy_violation"
	failedNoReason = "the run failed"
)

// streamLine is one line of `gemini --output-format stream-json`.
type streamLine struct {
	Type      string     `json:"type"`
	SessionID string     `json:"session_id"`
	Role      string     `json:"role"`
	Content   string     `json:"content"`
	Delta     bool       `json:"delta"`
	ToolName  string     `json:"tool_name"`
	ToolID    string     `json:"tool_id"`
	Status    string     `json:"status"`
	Params    parameters `json:"parameters"`
	Error     struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
	Stats *stats `json:"stats"`
}

// parameters is the part of the arguments of a tool call that names its target: a shell command, or the file of a file tool.
type parameters struct {
	Command  string `json:"command"`
	FilePath string `json:"file_path"`
}

// stats is the token count of the result line. Gemini counts the tokens of the process, and Input holds the cached tokens.
type stats struct {
	Input  int64 `json:"input_tokens"`
	Cached int64 `json:"cached"`
	Output int64 `json:"output_tokens"`
}

// Line reads the session id of an init line and the text of the assistant message so far. Gemini sends a message as chunks, so the adapter appends each chunk
// and returns the whole text; the caller keeps the last text, which is then the whole last message. An init line or a tool call starts a new message.
func (a *Adapter) Line(line string) (string, string) {
	parsed, err := model.Decode[streamLine](streamCommand, line)
	if err != nil {
		return "", ""
	}

	switch {
	case parsed.Type == initType:
		a.text.Reset()

		return parsed.SessionID, ""
	case parsed.Type == toolUseType:
		a.text.Reset()
	case parsed.Type == messageType && parsed.Role == assistantRole:
		return "", a.message(parsed)
	}

	return "", ""
}

// message adds the content of an assistant message line to the text so far and returns the text. A line that is not a chunk is a whole message and replaces the text.
func (a *Adapter) message(parsed streamLine) string {
	if !parsed.Delta {
		a.text.Reset()
	}

	a.text.WriteString(parsed.Content)

	return a.text.String()
}

// Calls reads one line of the output.
// A tool_use line of the shell tool is a shell call, counted once: the tool_result line of the same id adds no call. A result with status success puts the id in
// Succeeded, and an error of the type policy_violation puts it in Refused, because a hook refused the call and it never ran.
// The result line ends the run with the tokens of the process (Total). It carries no dollars. A result line with status error sets Failed.
// An error line is a warning of Gemini, not a failure. A line that is not valid JSON is Invalid.
func (*Adapter) Calls(line string) agent.Seen {
	if strings.TrimSpace(line) == "" {
		return agent.Seen{}
	}

	parsed, err := model.Decode[streamLine](streamCommand, line)
	if err != nil {
		return agent.Seen{Invalid: true}
	}

	switch parsed.Type {
	case toolUseType:
		return toolSeen(parsed)
	case resultType:
		return toolResultSeen(parsed)
	case finalType:
		return finalSeen(parsed)
	}

	return agent.Seen{}
}

// toolSeen is the line of a tool call: a shell call for the shell tool, and the call line for the stream that a reader follows.
func toolSeen(parsed streamLine) agent.Seen {
	target := cmp.Or(parsed.Params.Command, parsed.Params.FilePath)
	said := agent.Said{Call: true, Text: parsed.ToolName + ": " + target}

	if parsed.ToolName != shellTool {
		return agent.Seen{Said: []agent.Said{said}}
	}

	return agent.Seen{Shell: []agent.Call{{ID: parsed.ToolID, Text: parsed.Params.Command}}, Said: []agent.Said{said}}
}

// toolResultSeen is the result of a tool call: the id of a call that succeeded, or of a call that a hook refused.
func toolResultSeen(parsed streamLine) agent.Seen {
	switch {
	case parsed.Status == successStatus:
		return agent.Seen{Succeeded: []string{parsed.ToolID}}
	case parsed.Status == errorStatus && parsed.Error.Type == refusedError:
		return agent.Seen{Refused: []string{parsed.ToolID}}
	}

	return agent.Seen{}
}

// finalSeen is the line that ends the run: the tokens of the process, and the message of a run that failed.
func finalSeen(parsed streamLine) agent.Seen {
	seen := agent.Seen{Result: true}

	if parsed.Status == errorStatus {
		seen.Failed = cmp.Or(parsed.Error.Message, failedNoReason)
	}

	if s := parsed.Stats; s != nil {
		seen.Usage = agent.Tokens{Input: max(s.Input, 0), CachedInput: max(s.Cached, 0), Output: max(s.Output, 0)}
		seen.Counted, seen.Total = true, true
	}

	return seen
}
