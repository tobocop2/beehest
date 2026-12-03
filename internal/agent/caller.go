package agent

import "context"

// CallRequest is one model call with no tool loop: the model name, an optional system prompt and the prompt.
type CallRequest struct {
	Model  string
	System string
	Prompt string
}

// CallResult is the reply of one model call. The provider reports tokens and no dollars, so the cost comes from Prices.Estimate.
type CallResult struct {
	Text   string
	Tokens Tokens
}

// Caller makes one model call and returns the reply. Call blocks until the reply arrives or ctx ends.
type Caller interface {
	Call(ctx context.Context, req CallRequest) (CallResult, error)
}
