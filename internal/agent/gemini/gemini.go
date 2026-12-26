// Package gemini is the agent adapter for the Gemini CLI.
// The limits that a step author must know are in docs/design/agent-runs.md.
package gemini

import (
	"context"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// Name is the name the Gemini agent is chosen by.
const Name model.Agent = "gemini"

// Adapter is the Gemini CLI. It holds the text of the assistant message that the output lines of one run have built so far, so one value serves one run.
type Adapter struct {
	text strings.Builder
	// policies is the folder of the system policies of the machine, which can be missing.
	policies string
}

// New returns the Gemini adapter, with no message text. policies is the folder of the system policies of the machine (SystemPolicies).
func New(policies string) *Adapter { return &Adapter{policies: policies} }

// ReadUsage returns an unknown reading, because the adapter reads no usage window of Gemini. The pool picks such a runner only when no runner of the config reports usage.
func (*Adapter) ReadUsage(context.Context, model.Runner) model.Reading {
	return agent.NoUsage(Name)
}
