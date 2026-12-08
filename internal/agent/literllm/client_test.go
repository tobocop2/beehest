//go:build cgo

package literllm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	liter "github.com/xberg-io/liter-llm/packages/go/v2"

	"github.com/tobocop2/beehest/internal/agent"
)

// requestBuffer is the number of requests that the scripted endpoint can hold before a test reads them.
const requestBuffer = 8

const (
	testKey  = "sk-scripted"
	okReply  = `{"id":"c1","object":"chat.completion","created":1,"model":"scripted","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18,"prompt_tokens_details":{"cached_tokens":4}}}`
	noUsage  = `{"id":"c1","object":"chat.completion","created":1,"model":"scripted","choices":[{"index":0,"message":{"role":"assistant","content":"plain"},"finish_reason":"stop"}]}`
	noChoice = `{"id":"c1","object":"chat.completion","created":1,"model":"scripted","choices":[]}`
	toolOnly = `{"id":"c1","object":"chat.completion","created":1,"model":"scripted","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"t1","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
)

const (
	noMessage   = `{"id":"c1","object":"chat.completion","created":1,"model":"scripted","choices":[{"index":0,"finish_reason":"stop"}]}`
	nullMessage = `{"id":"c1","object":"chat.completion","created":1,"model":"scripted","choices":[{"index":0,"message":null,"finish_reason":"stop"}]}`
)

const (
	hugeUsage = `{"id":"c1","object":"chat.completion","created":1,"model":"scripted","choices":[{"index":0,"message":{"role":"assistant","content":"big"},"finish_reason":"stop"}],"usage":{"prompt_tokens":18446744073709551615,"completion_tokens":9223372036854775808,"total_tokens":0}}`
	reasoned  = `{"id":"c1","object":"chat.completion","created":1,"model":"scripted","choices":[{"index":0,"message":{"role":"assistant","content":"think"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":9,"total_tokens":12,"completion_tokens_details":{"reasoning_tokens":5}}}`
)

// seen is what the scripted endpoint received.
type seen struct {
	Path string
	Auth string
	Body struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
}

// endpoint starts a scripted OpenAI-compatible endpoint that answers every request with status and body. It sends what each request held on the channel.
func endpoint(t *testing.T, status int, body string) (string, <-chan seen) {
	t.Helper()

	requests := make(chan seen, requestBuffer)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := seen{Path: r.URL.Path, Auth: r.Header.Get("Authorization")}
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.NoError(t, json.Unmarshal(raw, &got.Body))
		requests <- got
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, err = w.Write([]byte(body))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	return server.URL + "/v1", requests
}

func newTestClient(t *testing.T, baseURL string) *Client {
	t.Helper()

	client, err := New(Options{APIKey: testKey, BaseURL: baseURL})
	require.NoError(t, err)
	t.Cleanup(client.Close)

	return client
}

func TestCall_SendsThePromptToTheEndpointAndReturnsTheTextAndTheTokens(t *testing.T) {
	t.Parallel()

	base, requests := endpoint(t, http.StatusOK, okReply)

	result, err := newTestClient(t, base).Call(context.Background(), agent.CallRequest{Model: "scripted", Prompt: "say hello"})

	require.NoError(t, err)
	got := <-requests
	assert.Equal(t, "hello", result.Text)
	assert.Equal(t, agent.Tokens{Input: 11, CachedInput: 4, Output: 7}, result.Tokens)
	assert.Equal(t, "/v1/chat/completions", got.Path)
	assert.Equal(t, "Bearer "+testKey, got.Auth)
	assert.Equal(t, "scripted", got.Body.Model)
	require.Len(t, got.Body.Messages, 1)
	assert.Equal(t, "user", got.Body.Messages[0].Role)
	assert.Equal(t, "say hello", got.Body.Messages[0].Content)
}

func TestCall_SendsTheSystemPromptBeforeTheUserPrompt(t *testing.T) {
	t.Parallel()

	base, requests := endpoint(t, http.StatusOK, okReply)

	_, err := newTestClient(t, base).Call(context.Background(), agent.CallRequest{Model: "scripted", System: "be brief", Prompt: "say hello"})

	require.NoError(t, err)
	got := <-requests
	require.Len(t, got.Body.Messages, 2)
	assert.Equal(t, "system", got.Body.Messages[0].Role)
	assert.Equal(t, "be brief", got.Body.Messages[0].Content)
	assert.Equal(t, "user", got.Body.Messages[1].Role)
}

func TestCall_AReplyWithNoUsageHasZeroTokens(t *testing.T) {
	t.Parallel()

	base, _ := endpoint(t, http.StatusOK, noUsage)

	result, err := newTestClient(t, base).Call(context.Background(), agent.CallRequest{Model: "scripted", Prompt: "x"})

	require.NoError(t, err)
	assert.Equal(t, "plain", result.Text)
	assert.Equal(t, agent.Tokens{}, result.Tokens)
}

func TestCall_AReplyWithNoTextIsAnError(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{"no_choice": noChoice, "tool_call_only": toolOnly} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, _ := endpoint(t, http.StatusOK, body)

			_, err := newTestClient(t, base).Call(context.Background(), agent.CallRequest{Model: "scripted", Prompt: "x"})

			require.ErrorIs(t, err, ErrNoReply)
		})
	}
}

func TestCall_ARefusedKeyIsAnAuthenticationError(t *testing.T) {
	t.Parallel()

	base, _ := endpoint(t, http.StatusUnauthorized, `{"error":{"message":"bad key","type":"invalid_request_error"}}`)

	_, err := newTestClient(t, base).Call(context.Background(), agent.CallRequest{Model: "scripted", Prompt: "x"})

	require.ErrorIs(t, err, liter.ErrAuthentication)
	assert.Contains(t, err.Error(), "scripted")
}

func TestCall_AnEndedContextStopsTheCall(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	_, err := newTestClient(t, server.URL+"/v1").Call(ctx, agent.CallRequest{Model: "scripted", Prompt: "x"})

	require.Error(t, err)
	assert.True(t, errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled), "got %v", err)
}

func TestNew_RefusesAnEmptyKeyWhenNoBaseURLIsSet(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-from-the-environment")

	_, err := New(Options{})

	require.ErrorIs(t, err, ErrNoKey)
	assert.NotContains(t, err.Error(), "Keychain")
	assert.Contains(t, err.Error(), "credential")
	assert.Contains(t, err.Error(), "base_url")
}

func TestCall_AnEmptyKeyWithABaseURLSendsNoAuthorizationHeader(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-from-the-environment")
	base, requests := endpoint(t, http.StatusOK, okReply)
	client, err := New(Options{BaseURL: base})
	require.NoError(t, err)
	t.Cleanup(client.Close)

	got, err := client.Call(context.Background(), agent.CallRequest{Model: "local", Prompt: "hi"})

	require.NoError(t, err)
	assert.Equal(t, "hello", got.Text)
	assert.Empty(t, (<-requests).Auth)
}

func TestCall_AnEmptyBaseURLSendsTheCallToTheHostOfTheProvider(t *testing.T) {
	connects := make(chan string, requestBuffer)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case connects <- r.Method + " " + r.Host:
		default:
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(proxy.Close)

	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("https_proxy", proxy.URL)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	t.Setenv("ALL_PROXY", proxy.URL)
	t.Setenv("all_proxy", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	client, err := New(Options{APIKey: testKey})
	require.NoError(t, err)
	t.Cleanup(client.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err = client.Call(ctx, agent.CallRequest{Model: "gpt-4o", Prompt: "x"})

	require.Error(t, err)
	select {
	case got := <-connects:
		assert.Equal(t, "CONNECT api.openai.com:443", got)
	default:
		t.Fatal("the call did not reach the host of the provider through the proxy")
	}
}

func TestCall_AChoiceWithNoMessageIsAnError(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{"missing": noMessage, "null": nullMessage} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, _ := endpoint(t, http.StatusOK, body)

			_, err := newTestClient(t, base).Call(context.Background(), agent.CallRequest{Model: "scripted", Prompt: "x"})

			require.Error(t, err)
			assert.Contains(t, err.Error(), "call the model scripted")
		})
	}
}

func TestCall_ACountAboveMaxInt64IsClamped(t *testing.T) {
	t.Parallel()

	base, _ := endpoint(t, http.StatusOK, hugeUsage)

	got, err := newTestClient(t, base).Call(context.Background(), agent.CallRequest{Model: "m", Prompt: "p"})

	require.NoError(t, err)
	assert.Equal(t, int64(math.MaxInt64), got.Tokens.Input)
	assert.Equal(t, int64(math.MaxInt64), got.Tokens.Output)
}

func TestCall_ReasoningTokensAreAPartOfTheOutput(t *testing.T) {
	t.Parallel()

	base, _ := endpoint(t, http.StatusOK, reasoned)

	got, err := newTestClient(t, base).Call(context.Background(), agent.CallRequest{Model: "m", Prompt: "p"})

	require.NoError(t, err)
	assert.Equal(t, agent.Tokens{Input: 3, Output: 9, Reasoning: 5}, got.Tokens)
}

func TestNewClient_ReportsAFailureOfTheNativeConstructor(t *testing.T) {
	t.Parallel()

	boom := errors.New("native refused")
	failing := func(liter.ClientOptions) (*liter.DefaultClient, error) { return nil, boom }

	_, err := newClient(failing, Options{APIKey: testKey})

	require.ErrorIs(t, err, boom)
}
