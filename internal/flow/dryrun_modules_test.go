package flow

import (
	"bytes"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/step"
)

// flowModules is the module list of a dry run that needs no module besides the flow module.
func flowModules() []step.Module { return []step.Module{StepModule()} }

// polishModule is a second module with one builtin, polish, that the flow module does not know. calls counts its calls.
func polishModule(calls *atomic.Int32) step.Module {
	return step.Module{Name: "extra", Builtins: []step.Builtin{{
		Name: "polish",
		Call: func(step.Call, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
			calls.Add(1)

			return starlark.String("polished"), nil
		},
	}}}
}

const dryPolishFlow = "def main(item):\n    polish()\n"

func TestDryRun_RunsAFileThatCallsABuiltinOfASecondModuleThatItIsGiven(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), append(flowModules(), polishModule(&calls)), dryFile(t, dryPolishFlow), "12", nil, &out), out.String())
	assert.Equal(t, int32(1), calls.Load(), "the dry run called the builtin of the second module once")
}

func TestDryRun_RefusesABuiltinOfASecondModuleThatItIsNotGiven(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), dryFile(t, dryPolishFlow), "12", nil, &out)

	require.Error(t, err)
	assert.Contains(t, err.Error()+out.String(), "polish")
}
