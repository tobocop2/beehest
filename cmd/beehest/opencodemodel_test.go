package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// subagentPrompt is the task that a scripted step gives to a subagent.
const subagentPrompt = "Look for a bug in the plan."

// modelStep is one answer of the scripted model: a call of a tool with its arguments, or a text that ends the run when tool is empty.
// The model sends nothing for the time quiet first.
type modelStep struct {
	tool  string
	args  map[string]any
	say   string
	quiet time.Duration
}

// scriptedModel is a chat endpoint on the loopback address that OpenCode uses as its provider. It answers the n-th request that offers tools with the n-th step
// of the script, or with the last step when the script is shorter, and it keeps every request body. A request that offers no tools is the title of the session:
// it gets a short text and uses no step. No model runs, and no call is paid.
// A request whose user message holds subagentPrompt comes from a subagent. It gets the steps of the subagent script in the same way and is not in last.
type scriptedModel struct {
	t        *testing.T
	server   *httptest.Server
	steps    []modelStep
	subagent []modelStep

	mu       sync.Mutex
	mains    int
	subs     int
	last     []byte
	requests bytes.Buffer
}

// newScriptedModel starts the endpoint and stops it when the test ends.
func newScriptedModel(t *testing.T, steps []modelStep) *scriptedModel {
	t.Helper()

	m := &scriptedModel{t: t, steps: steps}
	m.server = httptest.NewServer(http.HandlerFunc(m.serve))

	t.Cleanup(m.server.Close)

	return m
}

// url returns the address that the provider block of OpenCode names.
func (m *scriptedModel) url() string { return m.server.URL }

// seen returns every request body that the endpoint got, one after the other.
func (m *scriptedModel) seen() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.requests.String()
}

// toolTexts returns the text of each tool result that the last request carried, in the order of the calls.
func (m *scriptedModel) toolTexts() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var request struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}

	if err := json.Unmarshal(m.last, &request); err != nil {
		return nil
	}

	var texts []string

	for _, message := range request.Messages {
		if message.Role != "tool" {
			continue
		}

		var text string
		if json.Unmarshal(message.Content, &text) != nil {
			text = string(message.Content)
		}

		texts = append(texts, text)
	}

	return texts
}

func (m *scriptedModel) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(w, `{"data":[],"object":"list"}`)
		assert.NoError(m.t, err)

		return
	}

	raw, err := io.ReadAll(r.Body)
	if !assert.NoError(m.t, err) {
		return
	}

	var request struct {
		Tools    []json.RawMessage `json:"tools"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}

	assert.NoError(m.t, json.Unmarshal(raw, &request))

	fromSubagent := false
	for _, message := range request.Messages {
		fromSubagent = fromSubagent || message.Role == "user" && bytes.Contains(message.Content, []byte(subagentPrompt))
	}

	step := modelStep{say: "Fake title"}
	number := 0

	m.mu.Lock()
	m.requests.Write(raw)
	m.requests.WriteByte('\n')

	switch {
	case len(request.Tools) == 0:
	case fromSubagent:
		number = m.subs
		step = m.subagent[min(number, len(m.subagent)-1)]
		m.subs++
	default:
		number = m.mains
		step = m.steps[min(number, len(m.steps)-1)]
		m.last = raw
		m.mains++
	}
	m.mu.Unlock()

	time.Sleep(step.quiet)

	w.Header().Set("Content-Type", "text/event-stream")
	_, err = io.WriteString(w, m.stream(step, number))
	assert.NoError(m.t, err)
}

// stream returns the server-sent events of one answer in the form of a chat completion.
func (m *scriptedModel) stream(step modelStep, number int) string {
	out := m.chunk(map[string]any{"role": "assistant", "content": ""}, nil)

	if step.tool == "" {
		out += m.chunk(map[string]any{"content": step.say}, "stop")

		return out + "data: [DONE]\n\n"
	}

	arguments, err := json.Marshal(step.args)
	if err != nil {
		m.t.Errorf("encode the arguments of the call: %v", err)

		return ""
	}

	call := map[string]any{"index": 0, "id": "call_" + strconv.Itoa(number), "type": "function", "function": map[string]any{"name": step.tool, "arguments": string(arguments)}}
	out += m.chunk(map[string]any{"tool_calls": []any{call}}, nil)
	out += m.chunk(map[string]any{}, "tool_calls")

	return out + "data: [DONE]\n\n"
}

// chunk returns one event. An event that carries a finish reason also carries the token counts.
func (m *scriptedModel) chunk(delta map[string]any, finish any) string {
	choice := map[string]any{"index": 0, "delta": delta, "finish_reason": finish}
	body := map[string]any{"id": "chatcmpl-1", "object": "chat.completion.chunk", "created": 1, "model": "fake-model", "choices": []any{choice}}

	if finish != nil {
		body["usage"] = map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
	}

	raw, err := json.Marshal(body)
	if err != nil {
		m.t.Errorf("encode the event: %v", err)

		return ""
	}

	return "data: " + string(raw) + "\n\n"
}
