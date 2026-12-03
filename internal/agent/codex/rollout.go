package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/tobocop2/beehest/internal/agent"
)

// tokenCountEvent is the part of a rollout line that holds the token total of the thread.
type tokenCountEvent struct {
	Payload tokenCountPayload `json:"payload"`
}

// tokenCountPayload is the payload of an event. Info is nil for a token_count event that has no total yet.
type tokenCountPayload struct {
	Type string     `json:"type"`
	Info *tokenInfo `json:"info"`
}

// tokenInfo holds the total of the thread in the usage shape of the stream.
type tokenInfo struct {
	Total usage `json:"total_token_usage"`
}

// SessionTotal returns the token total of the thread that the rollout file holds: the last token_count event that has a total. Codex restores that total when it
// resumes the thread, so it is the count that the next run of the thread starts from. A missing file, a file with no total and a line that does not decode (a
// line that a kill cut) count nothing.
func SessionTotal(rollout string) agent.Tokens {
	file, err := os.Open(filepath.Clean(rollout))
	if err != nil {
		return agent.Tokens{}
	}
	defer func() { _ = file.Close() }()

	var total agent.Tokens

	reader := bufio.NewReader(file)

	for {
		line, err := reader.ReadBytes('\n')
		if seen, ok := totalOf(line); ok {
			total = seen
		}

		if err != nil {
			return total
		}
	}
}

// totalOf returns the thread total of one rollout line, and whether the line is a token_count event with a total.
func totalOf(line []byte) (agent.Tokens, bool) {
	if !bytes.Contains(line, []byte("token_count")) {
		return agent.Tokens{}, false
	}

	var event tokenCountEvent
	if json.Unmarshal(line, &event) != nil || event.Payload.Type != "token_count" || event.Payload.Info == nil {
		return agent.Tokens{}, false
	}

	u := event.Payload.Info.Total

	return agent.Tokens{Input: max(u.Input, 0), CachedInput: max(u.Cached, 0), Output: max(u.Output, 0), Reasoning: max(u.Reasoning, 0)}, true
}
