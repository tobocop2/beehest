package agenttest

import (
	"context"

	"github.com/tobocop2/beehest/internal/agent"
)

// FakeCaller is an agent.Caller for tests. It records each request and returns Result and Err.
type FakeCaller struct {
	Result   agent.CallResult
	Err      error
	Requests []agent.CallRequest
}

var _ agent.Caller = (*FakeCaller)(nil)

// Call records the request and returns the scripted reply.
func (f *FakeCaller) Call(_ context.Context, req agent.CallRequest) (agent.CallResult, error) {
	f.Requests = append(f.Requests, req)

	return f.Result, f.Err
}
