package flow

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/step"
)

// oldPullModules are the modules of the build whose pr_read had no field head.
func oldPullModules() []step.Module {
	engine := StepModule()

	engine.Builtins = slices.Clone(engine.Builtins)
	for i, builtin := range engine.Builtins {
		if builtin.Name != prReadKind {
			continue
		}

		engine.Builtins[i].Call = func(c step.Call, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			s, ok := c.(*script)
			if !ok {
				return nil, errFake
			}

			var id, label string
			if err := unpack(b, args, kwargs, map[string]any{idKeyword: &id, nameKeyword: &label}); err != nil {
				return nil, err
			}

			return s.durable(prReadKind, label, func(ctx context.Context, name string) (stepResult, error) {
				result, err := s.readPull(testItem)(ctx, name)
				delete(result.Outputs, headField)

				return result, err
			})
		}
	}

	return []step.Module{engine}
}

func TestPRRead_AnOpenRunThatRecordedNoHeadGoesOnWithAnEmptyHead(t *testing.T) {
	t.Parallel()

	h, _ := readsHarness(t, pullFake(func(f *model.PullFacts) { f.Head = headsTip }))
	h.opts.Modules = oldPullModules()
	file := writeFlow(t, "def main(item):\n    pull = pr_read(name = \"a\")\n    wait(name = \"ask\", question = \"Go?\", timeout = \"1h\")\n"+
		"    command(name = \"seen\", run = [\"seen\", \"head=\" + pull.head])\n")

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
	require.NoError(t, waitOn(t, waiting[error]{what: "the resumed run to end", run: runOfClient(t, h.client(t, testVersion)), ch: resumed}))
	assert.Equal(t, []string{"head="}, seenBy(t, h))
}
