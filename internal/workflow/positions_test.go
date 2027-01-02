package workflow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
)

// positionalKeywords lists the keywords that a call can pass by position. A new keyword takes a name only, unless it is added here on purpose.
var positionalKeywords = map[string][]string{
	"cancel":   {"run"},
	"env":      {"name", "default"},
	"gather":   {"runs"},
	"patched":  {"name"},
	"progress": {"runs", "key"},
	"publish":  {"key", "value"},
	"recv":     {"topic"},
	"sleep":    {"duration"},
	"spawn":    {"items"},
	"stream":   {"run"},
	"wait":     {"question"},
}

// destinationOf is a destination that Unpack takes for the keyword.
func destinationOf(param Param) any {
	if dest := goDestination(param.Kind); dest != nil && !param.AsValue {
		return dest
	}

	return new(starlark.Value)
}

func TestSignatures_OnlyTheListedKeywordsTakeAPosition(t *testing.T) {
	t.Parallel()

	found := map[string][]string{}

	for _, builtin := range Signed() {
		params, _ := Signature(builtin)

		for i, param := range params {
			if !param.Positional {
				continue
			}

			assert.Len(t, found[builtin], i, "%s: the keywords that take a position stand first, and %s does not", builtin, param.Name)
			found[builtin] = append(found[builtin], param.Name)
		}
	}

	assert.Equal(t, positionalKeywords, found)
}

func TestUnpack_ARunGivesTheTextOfTheCheckForAnOldAndAMissingArgument(t *testing.T) {
	t.Parallel()

	params, _ := Signature("gather")
	into := map[string]any{}

	for _, param := range params {
		into[param.Name] = destinationOf(param)
	}

	args := starlark.Tuple{starlark.NewList(nil)}
	advice := "Use failure = \"raise\" to stop this run when a run failed, or failure = \"return\" to read each outcome."
	old := []starlark.Tuple{{starlark.String("fail"), starlark.String("return")}}

	require.EqualError(t, Unpack(params, "gather", args, old, into), "gather takes no argument fail. It is failure now. "+advice)
	require.EqualError(t, Unpack(params, "gather", args, nil, into), "gather needs the `failure` keyword. Add failure = ... to the call. "+advice)
}

func TestUnpack_EveryBuiltinRefusesAValueAtThePositionOfAKeywordThatTakesANameOnly(t *testing.T) {
	t.Parallel()

	refused := 0

	for _, builtin := range Signed() {
		params, _ := Signature(builtin)
		marked := len(positionalKeywords[builtin])

		if marked == len(params) {
			continue
		}

		refused++

		args := make(starlark.Tuple, marked+1)
		for i := range args {
			args[i] = starlark.String("x")
		}

		into := map[string]any{}
		for _, param := range params {
			into[param.Name] = destinationOf(param)
		}

		name := params[marked].Name
		err := Unpack(params, builtin, args, nil, into)

		require.EqualError(t, err, builtin+" takes the argument "+name+" by name only. Write "+name+" = ... in the call", builtin)
	}

	assert.Positive(t, refused)
}
