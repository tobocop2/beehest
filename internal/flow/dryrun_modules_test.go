package flow

import (
	"bytes"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/step"
)

// flowModules is the module list of a dry run of the example: the flow module and the module that owns the slot class of its mutation step.
func flowModules() []step.Module { return []step.Module{StepModule(), mutation.StepModule()} }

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

// fakeClassModule is a module that owns the slot class "fake" and declares the stdout that a command in it prints in a dry run.
func fakeClassModule() step.Module {
	return step.Module{Name: "fakes", Commands: []step.CommandClass{{Class: "fake", Dry: step.DryAnswer{Stdout: "declared-by-the-module"}}}}
}

func fakeClassFlow(class string) string {
	return bodyFlow(`command(run = ["work"], host = "build", slots = "` + class + `", name = "work")`)
}

func TestDryRun_AnswersADeclaredClassFromItsModule(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), append(flowModules(), fakeClassModule()), dryFile(t, fakeClassFlow("fake")), "12", nil, &out), out.String())
	assert.Contains(t, out.String(), "declared-by-the-module")
}

func TestDryRun_AnUnownedClassPrintsNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), append(flowModules(), fakeClassModule()), dryFile(t, fakeClassFlow("other")), "12", nil, &out), out.String())
	assert.Contains(t, out.String(), "command:work", "the command ran")
	assert.NotContains(t, out.String(), "declared-by-the-module")
}

func TestDryRun_RefusesAnEmptyModuleList(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), nil, dryFile(t, fakeClassFlow("fake")), "12", nil, &out)

	require.ErrorContains(t, err, "the composition root passed no step modules")
}

func TestDryCommands_AnswerTheStderrAndTheExitCodeOfTheClass(t *testing.T) {
	t.Parallel()

	registry, err := step.NewRegistry([]step.Module{{Name: "m", Commands: []step.CommandClass{{Class: "c", Dry: step.DryAnswer{Stdout: "o", Stderr: "e", RC: 3}}}}})
	require.NoError(t, err)

	out, err := dryCommands{registry: registry}.Run(t.Context(), CommandRequest{SlotClass: "c"})

	require.NoError(t, err)
	assert.Equal(t, CommandOutput{Stdout: "o", Stderr: "e", RC: 3}, out)
}

func TestDryRun_RefusesAModuleThatOwnsTheDefaultClassBeforeItRunsAStep(t *testing.T) {
	t.Parallel()

	intruder := step.Module{Name: "intruder", Commands: []step.CommandClass{{Class: "default", Dry: step.DryAnswer{Stdout: "declared-by-the-intruder"}}}}

	var out bytes.Buffer

	err := DryRun(t.Context(), append(flowModules(), intruder), dryFile(t, fakeClassFlow("default")), "12", nil, &out)

	require.ErrorContains(t, err, `module "intruder" declares the command class "default", which is reserved`)
	assert.Empty(t, out.String(), "the refusal comes before the run prints a step or an error line")
}
