package flow

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestStepModule_EveryBuiltinAndEachOfItsKeywordsHasADoc(t *testing.T) {
	t.Parallel()

	seen := 0

	for _, builtin := range StepModule().Builtins {
		seen++

		assert.NotEmpty(t, builtin.Doc, "builtin %s has no doc", builtin.Name)

		for _, param := range builtin.Params {
			assert.NotEmpty(t, param.Doc, "keyword %s.%s has no doc", builtin.Name, param.Name)
		}
	}

	assert.Equal(t, len(stepDefs()), seen)
}

func TestBuiltinDocs_EveryLineIsAnEntryOfABuiltinOfTheModule(t *testing.T) {
	t.Parallel()

	lines := 0

	for _, line := range strings.Split(builtinDocText, "\n") {
		if line != "" {
			lines++
		}
	}

	docs := builtinDocs()
	assert.Len(t, docs, lines)

	names := map[string]bool{}
	for _, def := range stepDefs() {
		names[def.name] = true
	}

	for name := range docs {
		assert.True(t, names[name], "the docs name %s, which is no builtin of the module", name)
	}
}

func TestStepModule_ADefaultBelongsToAnOptionalKeyword(t *testing.T) {
	t.Parallel()

	for _, builtin := range StepModule().Builtins {
		for _, param := range builtin.Params {
			if param.Default == "" {
				continue
			}

			assert.False(t, param.Required, "%s.%s is required and has a default", builtin.Name, param.Name)
		}
	}
}

// runtimeDefaults reads each documented default from the arguments that a call gets when it leaves the keyword out, as the call unpacks them.
func runtimeDefaults(t *testing.T) map[string]string {
	t.Helper()

	named := func(name string) *starlark.Builtin { return starlark.NewBuiltin(name, nil) }
	pair := func(keyword string, value starlark.Value) starlark.Tuple {
		return starlark.Tuple{starlark.String(keyword), value}
	}
	words := func(items ...string) starlark.Value {
		values := make([]starlark.Value, 0, len(items))
		for _, item := range items {
			values = append(values, starlark.String(item))
		}

		return starlark.NewList(values)
	}

	agent, _, err := agentCall(named("agent"), nil, []starlark.Tuple{pair("prompt", starlark.String("p")), pair("model", starlark.String("m"))})
	require.NoError(t, err)

	command, err := commandArgs(named("command"), nil, []starlark.Tuple{pair("run", words("true"))})
	require.NoError(t, err)

	write, err := writeCall(named("write"), nil, []starlark.Tuple{pair("run", words("true"))})
	require.NoError(t, err)

	read, err := earlierReadsCall(named("earlier_reads"), nil, []starlark.Tuple{pair("kind", starlark.String("wait")), pair("name", starlark.String("n"))})
	require.NoError(t, err)

	wait, err := waitArgs(named("wait"), nil, []starlark.Tuple{pair("to", words("alice"))})
	require.NoError(t, err)

	return map[string]string{
		"agent.output_tries":    strconv.Itoa(agent.tries),
		"agent.edits":           starlark.Bool(agent.edits).String(),
		"agent.timeout_as_stop": starlark.Bool(agent.timeoutAsStop).String(),
		"command.retries":       strconv.Itoa(command.retries),
		"command.failure":       strconv.Quote(command.failure),
		"earlier_reads.own_run": starlark.Bool(read.own).String(),
		"wait.quorum":           strconv.Itoa(wait.asked.Quorum),
		"write.retries":         strconv.Itoa(write.retries),
	}
}

func TestStepModule_EachDocumentedDefaultIsTheValueTheRuntimeTakesWhenTheCallLeavesTheKeywordOut(t *testing.T) {
	t.Parallel()

	documented := map[string]string{}

	for _, builtin := range StepModule().Builtins {
		for _, param := range builtin.Params {
			if param.Default != "" {
				documented[builtin.Name+"."+param.Name] = param.Default
			}
		}
	}

	assert.Equal(t, runtimeDefaults(t), documented)
}

func TestDocs_EveryTextThatNamesTheRunsOfSpawnNamesTheRunsOfRoundPassToo(t *testing.T) {
	t.Parallel()

	docs := builtinDocs()
	checked := 0

	for _, name := range []string{"cancel", "first_of", "gather", "progress", "send", "stream"} {
		params, _ := workflow.Signature(name)
		texts := []string{docs[name]}

		for _, p := range workflow.Described(name, params) {
			texts = append(texts, p.Doc)
		}

		for _, text := range texts {
			if !strings.Contains(text, "spawn") {
				continue
			}

			checked++

			assert.Contains(t, text, "round_pass", "%s names the runs of spawn and not those of round_pass: %s", name, text)
		}
	}

	assert.Equal(t, 11, checked)
}

func TestRunSet_ARunThatRoundPassReturnedIsAChildForEveryCallThatTakesRuns(t *testing.T) {
	t.Parallel()

	adopted := spawnedRun{Item: "21", Run: "item-21-r1"}
	stranger := spawnedRun{Item: "22", Run: "item-22-r1"}
	s := &script{}
	s.adopt([]spawnedRun{adopted})

	checks := map[string]func([]spawnedRun) ([]spawnedRun, error){"gather and first_of": s.checkChildren, "progress, send, stream and cancel": s.liveRuns}

	for name, check := range checks {
		got, err := check([]spawnedRun{adopted})
		require.NoError(t, err, name)
		assert.Equal(t, []spawnedRun{adopted}, got, name)

		_, err = check([]spawnedRun{stranger})
		require.ErrorContains(t, err, "run item-22-r1 is not a child of this run", name)
	}
}
