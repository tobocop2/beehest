//go:build cgo

// Package literllm is the agent.Caller that calls a model provider through the liter-llm native library. It builds with cgo only.
package literllm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	liter "github.com/xberg-io/liter-llm/packages/go/v2"

	"github.com/tobocop2/beehest/internal/agent"
)

// ErrNoKey is returned when both the API key and the base URL are empty. A runner with no base URL needs the credential of its key; a runner with a base URL may have no key.
var ErrNoKey = errors.New("liter-llm needs an API key or a base URL: set the credential of the runner, or its base_url for a local server")

// ErrNoReply is returned when the provider answers with no text.
var ErrNoReply = errors.New("the provider answered with no text")

// Options holds the key and the optional host of one client. An empty BaseURL means the host of the provider of the model. An empty APIKey with a BaseURL sends no Authorization header.
type Options struct {
	APIKey  string
	BaseURL string
}

// Client is an agent.Caller over one liter-llm client.
type Client struct {
	native *liter.DefaultClient
}

var _ agent.Caller = (*Client)(nil)

type creator func(liter.ClientOptions) (*liter.DefaultClient, error)

// New returns a client for the options.
func New(opts Options) (*Client, error) {
	return newClient(liter.CreateClientWithOptions, opts)
}

func newClient(create creator, opts Options) (*Client, error) {
	if opts.APIKey == "" && opts.BaseURL == "" {
		return nil, ErrNoKey
	}

	native, err := create(clientOptions(opts))
	if err != nil {
		return nil, fmt.Errorf("create the liter-llm client: %w", err)
	}

	return &Client{native: native}, nil
}

// clientOptions passes no base URL when the URL is empty, so that the binding uses the host of the provider.
func clientOptions(opts Options) liter.ClientOptions {
	got := liter.ClientOptions{APIKey: opts.APIKey}
	if opts.BaseURL != "" {
		got.BaseURL = &opts.BaseURL
	}

	return got
}

// Close frees the native client. The client makes no call after Close.
func (c *Client) Close() {
	c.native.Free()
}

// Call sends the prompt to the model and returns the text and the token counts.
func (c *Client) Call(ctx context.Context, req agent.CallRequest) (agent.CallResult, error) {
	resp, err := c.native.ChatWithContext(ctx, liter.ChatCompletionRequest{Model: req.Model, Messages: messages(req)})
	if err != nil {
		return agent.CallResult{}, fmt.Errorf("call the model %s: %w", req.Model, err)
	}

	text, ok := replyText(resp)
	if !ok {
		return agent.CallResult{}, fmt.Errorf("call the model %s: %w", req.Model, ErrNoReply)
	}

	return agent.CallResult{Text: text, Tokens: tokens(resp.Usage)}, nil
}

// replyText returns the text of the first choice. The wire format needs a message in every choice, but the binding types the message as a pointer, so a nil message is a reply with no text.
func replyText(resp *liter.ChatCompletionResponse) (string, bool) {
	if len(resp.Choices) == 0 || resp.Choices[0].Message == nil || resp.Choices[0].Message.Content == nil {
		return "", false
	}

	return resp.Choices[0].Message.Content.Text(), true
}

func messages(req agent.CallRequest) []liter.Message {
	var list []liter.Message
	if req.System != "" {
		list = append(list, liter.Message{Role: "system", System: &liter.SystemMessage{Content: content(req.System)}})
	}

	return append(list, liter.Message{Role: "user", User: &liter.UserMessage{Content: content(req.Prompt)}})
}

// content encodes text as the JSON string that the binding stores for a message.
func content(text string) liter.UserContent {
	raw, _ := json.Marshal(text) //nolint:errcheck // marshaling a string cannot fail

	return liter.UserContent(raw)
}

func tokens(usage *liter.Usage) agent.Tokens {
	if usage == nil {
		return agent.Tokens{}
	}

	got := agent.Tokens{Input: count(usage.PromptTokens), Output: count(usage.CompletionTokens)}
	if usage.PromptTokensDetails != nil {
		got.CachedInput = count(usage.PromptTokensDetails.CachedTokens)
	}

	if usage.CompletionTokensDetails != nil {
		got.Reasoning = count(usage.CompletionTokensDetails.ReasoningTokens)
	}

	return got
}

// count converts a token count of the provider to int64.
func count(n uint64) int64 {
	return int64(min(n, math.MaxInt64))
}
