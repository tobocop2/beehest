package flow

import (
	"context"
	"slices"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/step"
)

// oldWait is the wait of the build before the patch for people: it takes every answer from the inbox of the run and reads no comment, whatever the call names in via.
func (s *script) oldWait(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	plan, err := waitArgs(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	got, err := s.listen(plan)
	if err != nil {
		return nil, err
	}

	return s.durableWith("wait", plan.label, waitZeros(), func(context.Context, string) (stepResult, error) {
		return stepResult{Outputs: answerOutputs(got.answer, got.answers, got.verified, got.timedOut)}, nil
	})
}

// oldBuildModules are the modules of the build before the patch for people: the engine module with the wait builtin that reads the inbox only.
func oldBuildModules() []step.Module {
	engine := StepModule()

	engine.Builtins = slices.Clone(engine.Builtins)
	for i, builtin := range engine.Builtins {
		if builtin.Name != "wait" {
			continue
		}

		engine.Builtins[i].Call = func(c step.Call, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			s, ok := c.(*script)
			if !ok {
				return nil, errFake
			}

			return s.oldWait(b, args, kwargs)
		}
	}

	return []step.Module{engine}
}

// oldBuild makes every engine of the harness run the build before the patch for people, so a wait with `to` and no `via` reads the inbox.
func (h *harness) oldBuild() { h.opts.Modules = oldBuildModules() }
