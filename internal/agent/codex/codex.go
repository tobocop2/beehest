// Package codex is the agent adapter for the Codex CLI.
// The limits that a step author must know are in docs/design/agent-runs.md.
package codex

import (
	"context"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// Name is the name the Codex agent is chosen by.
const Name model.Agent = "codex"

// Adapter is the Codex CLI.
type Adapter struct{}

// New returns the Codex adapter.
func New() Adapter { return Adapter{} }

// ReadUsage returns an unknown reading, because the adapter reads no usage window of Codex. The pool picks such a runner only when no runner of the config reports usage.
func (Adapter) ReadUsage(context.Context, model.Runner) model.Reading {
	return agent.NoUsage(Name)
}
