package flow

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
)

func TestStepModule_EveryBuiltinOfTheCoreGroupAndEachOfItsKeywordsHasADoc(t *testing.T) {
	t.Parallel()

	core := map[string]bool{}
	for _, def := range runDefs() {
		core[def.name] = true
	}

	seen := 0

	for _, builtin := range StepModule().Builtins {
		if !core[builtin.Name] {
			continue
		}

		seen++

		assert.NotEmpty(t, builtin.Doc, "builtin %s has no doc", builtin.Name)

		for _, param := range builtin.Params {
			assert.NotEmpty(t, param.Doc, "keyword %s.%s has no doc", builtin.Name, param.Name)
		}
	}

	assert.Equal(t, len(core), seen)
}

func TestBuiltinDocs_EveryLineIsAnEntryOfABuiltinOfTheCoreGroup(t *testing.T) {
	t.Parallel()

	lines := 0

	for _, line := range strings.Split(coreDocs, "\n") {
		if line != "" {
			lines++
		}
	}

	docs := builtinDocs()
	assert.Len(t, docs, lines)

	names := map[string]bool{}
	for _, def := range runDefs() {
		names[def.name] = true
	}

	for name := range docs {
		assert.True(t, names[name], "the docs name %s, which is no builtin of the core group", name)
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
