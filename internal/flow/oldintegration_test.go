package flow

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/roundintegration"
	"github.com/tobocop2/beehest/internal/step"
)

// oldIntegration is integration_pull of the build before it had the field error: it records the number and the state only.
func (s *script) oldIntegration(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var req roundintegration.Request

	var label, failure string

	var forbid starlark.Value

	// The engine wants a destination for each keyword of the signature. The old build ignored none of them but failure, which it did not have.
	err := unpack(b, args, kwargs, map[string]any{baseKeyword: &req.Base, "into": &req.Into, prKeyword: &req.PR, titleKeyword: &req.Title, failureKeyword: &failure, forbidKeyword: &forbid, nameKeyword: &label})
	if err != nil {
		return nil, err
	}

	return s.durable(roundIntegrationKind, label, func(ctx context.Context, name string) (stepResult, error) {
		result, err := s.integrate(ctx, req)

		return s.ended(ctx, name, stepResult{Outputs: map[string]any{numberField: result.PR, stateField: result.State}}, err)
	})
}

// oldIntegrationModules are the modules of the build whose integration_pull had no field error.
func oldIntegrationModules() []step.Module {
	engine := StepModule()

	engine.Builtins = slices.Clone(engine.Builtins)
	for i, builtin := range engine.Builtins {
		if builtin.Name != roundIntegrationKind {
			continue
		}

		engine.Builtins[i].Call = func(c step.Call, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			s, ok := c.(*script)
			if !ok {
				return nil, errFake
			}

			return s.oldIntegration(b, args, kwargs)
		}
	}

	return []step.Module{engine}
}

func TestIntegrationPullStep_ARecordOfAnOlderBuildHasAnEmptyError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.rounds = &spyRounds{integrate: roundintegration.Result{PR: 9, State: "OPEN"}}
	h.opts.Modules = oldIntegrationModules()
	file := writeFlow(t, "def main(item):\n    out = integration_pull(base = \"integration\", into = \"main\", pr = 4)\n"+
		"    wait(name = \"ask\", question = \"Go?\", timeout = \"1h\")\n    command(name = \"seen\", run = [\"seen\", \"error=\" + out.error])\n")

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	ended := make(chan error, 1)

	go func() {
		_, runErr := first.RunFile(testItem, testProject, file, modeOff())
		ended <- runErr
	}()

	stepRecorded(t, first, deadlineStep)
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	require.Error(t, receive(t, ended))

	h.opts.Modules = []step.Module{StepModule()}
	next := h.engine(t)
	resumed := make(chan error, 1)

	go func() {
		_, runErr := next.RunFile(testItem, testProject, file, modeOff())
		resumed <- runErr
	}()

	require.NoError(t, h.client(t, testVersion).Reply(testItem, Reply{Text: "go"}))
	require.NoError(t, waitOn(t, waiting[error]{what: "the resumed run to end", ch: resumed, steps: storeSteps(next.ctx)}))
	assert.Equal(t, []string{"error="}, seenBy(t, h))
}
