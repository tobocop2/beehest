package claude

import (
	"encoding/json"

	"github.com/tobocop2/beehest/internal/agent"
)

// inputLine is one user message on the standard input of a stream-json run. The CLI writes a line with the same uuid when the message enters the session,
// and it drops a second message with a uuid that the session holds.
type inputLine struct {
	Type    string       `json:"type"`
	UUID    string       `json:"uuid,omitempty"`
	Session string       `json:"session_id"`
	Parent  *string      `json:"parent_tool_use_id"`
	Message inputMessage `json:"message"`
}

type inputMessage struct {
	Role    string      `json:"role"`
	Content []inputText `json:"content"`
}

type inputText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// messageInput is how the CLI takes messages while it runs. It ends after its turn only when its input closes.
func messageInput() *agent.Input {
	return &agent.Input{Args: []string{"--input-format", streamJSON, "--replay-user-messages"}, Line: messageLine}
}

// messageLine returns the input line of one user message.
func messageLine(id, text string) string {
	line := inputLine{Type: userType, UUID: id, Message: inputMessage{Role: userType, Content: []inputText{{Type: "text", Text: text}}}}
	raw, _ := json.Marshal(line) //nolint:errcheck,errchkjson // a struct of strings always encodes

	return string(raw)
}

// toldOf returns the uuid of a line that says that a message from the standard input is in the session.
func toldOf(value any) []string {
	if lineType(value) != userType {
		return nil
	}

	line, _ := value.(map[string]any) //nolint:errcheck // lineType found an object
	id, _ := line["uuid"].(string)    //nolint:errcheck // a missing uuid reads as ""

	if line["isReplay"] != true || id == "" {
		return nil
	}

	return []string{id}
}
