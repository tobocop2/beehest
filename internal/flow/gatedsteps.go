package flow

import (
	"context"
	"maps"

	"go.starlark.net/starlark"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
)

// requiredSteps are the names of the steps that the gate list of the project gives now. A project with a gate string has no list, and a gate records none.
// The gate calls it and records the names in the required field of its result.
func (e *Engine) requiredSteps(project string) []string {
	facts := e.facts(project)
	if len(facts.GateSteps) == 0 {
		return nil
	}

	return gatepkg.StepNames(facts)
}

// recordGate records the outputs of a gate call as its own step, so a replay reads them and runs no gate again.
// The record holds the name of its own step in the field step, so a later call can name the gate that a result came from.
func (s *script) recordGate(label string, outputs map[string]any) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	recorded, err := s.durableOutputs("gate", label, nil, func(_ context.Context, name string) (stepResult, error) {
		recorded := maps.Clone(outputs)
		recorded[stepField] = name

		return stepResult{Outputs: recorded}, nil
	})
	if err != nil {
		return nil, err
	}

	s.keepGate(recorded)

	// The digest of the gate key is for the status that a landing posts, and the host, the log and the test counts are for the status of the run. The workflow sees no such field.
	visible := maps.Clone(recorded)
	for _, field := range []string{gateKeyField, gateHostField, gateLogField, gateTestsField} {
		delete(visible, field)
	}

	return result(visible)
}
