package flow

import (
	"fmt"
	"maps"
	"strings"

	"go.starlark.net/starlark"
)

// judgingLocal marks the thread that runs an output_check, on which no step builtin runs.
const judgingLocal = "output_check"

// judge returns the function that runs check, the output_check of an agent call, on the outputs of a step, or nil for no check.
func (s *script) judge(check starlark.Callable) func(map[string]any) (string, error) {
	if check == nil {
		return nil
	}

	return func(outputs map[string]any) (string, error) { return s.reasonOf(check, outputs) }
}

// reasonOf is what check returns for a step with the outputs.
func (s *script) reasonOf(check starlark.Callable, outputs map[string]any) (string, error) {
	step, err := result(withZeros(maps.Clone(outputs), agentZeros()))
	if err != nil {
		return "", err
	}

	thread := s.e.thread(s.in.Item)
	thread.SetLocal(judgingLocal, true)

	said, err := starlark.Call(thread, check, starlark.Tuple{step}, nil)
	if err != nil {
		return "", where(err)
	}

	reason, isText := starlark.AsString(said)
	if !isText {
		return "", fmt.Errorf("the output_check returned a %s. Return a text: empty when the outputs are good, else the reason", said.Type())
	}

	return reason, nil
}

// builtinCall is the Go function of a Starlark builtin.
type builtinCall = func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error)

// noStepInCheck refuses the builtin on the thread of an output_check, which only reads. struct builds a value and stays.
func noStepInCheck(call builtinCall) builtinCall {
	return func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		if thread.Local(judgingLocal) != nil && b.Name() != structBuiltin {
			return nil, fmt.Errorf("an output_check reads the outputs only and cannot call %s. Call it after the agent step returns", b.Name())
		}

		return call(thread, b, args, kwargs)
	}
}

// judged returns what the output_check of the call says is wrong with outputs, or an empty text. A run that a cap stopped wrote no outputs to check.
func (a agentArgs) judged(outputs map[string]any) (string, error) {
	if a.judge == nil || outputs["stop"] != "" {
		return "", nil
	}

	reason, err := a.judge(outputs)

	return strings.TrimSpace(reason), err
}
