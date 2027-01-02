package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestCheck_ReportsAnAgentCallWithABadFallback(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, fallback, want string }{
		{"blank model", `{"model": " ", "runner": "oc-free", "free": True}`, "fallback.model"},
		{"free false", `{"model": "m", "runner": "oc-free", "free": False}`, "paid fallback is not allowed"},
		{"extra key", `{"model": "m", "runner": "oc-free", "free": True, "cost": 1}`, "fallback.cost is not a key of the fallback"},
		{"key that is no text", `{1: "m", "runner": "oc-free", "free": True}`, "fallback.1 is not a key of the fallback"},
		{"nested fallback", `{"model": "m", "runner": "oc-free", "free": True, "fallback": {}}`, "fallback.fallback is not a key of the fallback"},
		{"not a dict", `"free-model"`, "fallback"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := checkText(t, "def main(item):\n    agent(prompt = \"p\", model = \"m\", fallback = "+tc.fallback+")\n")

			require.NotEmpty(t, got)
			assert.Contains(t, got[0], tc.want)
		})
	}
}

func TestCheck_AcceptsAnAgentCallWithAFallbackOrOneThatTheRunFills(t *testing.T) {
	t.Parallel()

	got := checkText(t, "def main(item):\n"+
		"    agent(prompt = \"p\", model = \"m\", fallback = {\"model\": \"free\", \"runner\": \"oc-free\", \"free\": True})\n"+
		"    agent(prompt = \"p\", model = \"m\", fallback = {\"model\": str(item), \"runner\": \"oc-free\", \"free\": True})\n"+
		"    agent(prompt = \"p\", model = \"m\", fallback = {\"runner\": \"oc-free\", \"free\": str(item)})\n"+
		"    agent(prompt = \"p\", model = \"m\", fallback = None)\n"+
		"    agent(prompt = \"p\", model = \"m\", fallback = item)\n")

	assert.Empty(t, got)
}

func TestReadFallback_ADictOfTheThreeKeysIsTheFallbackAndNoneIsNoFallback(t *testing.T) {
	t.Parallel()

	dict := starlark.NewDict(3)
	require.NoError(t, dict.SetKey(starlark.String("model"), starlark.String("free-model")))
	require.NoError(t, dict.SetKey(starlark.String("runner"), starlark.String("oc-free")))
	require.NoError(t, dict.SetKey(starlark.String("free"), starlark.True))

	got, err := workflow.ReadFallback(dict)

	require.NoError(t, err)
	assert.Equal(t, workflow.Fallback{Model: "free-model", Runner: "oc-free"}, got)

	none, err := workflow.ReadFallback(starlark.None)

	require.NoError(t, err)
	assert.Equal(t, workflow.Fallback{}, none)
}

func TestReadFallback_AValueThatIsNoDictIsRefusedWithItsType(t *testing.T) {
	t.Parallel()

	_, err := workflow.ReadFallback(starlark.String("free-model"))

	require.ErrorContains(t, err, "fallback must be a dict, not a string")
}

func TestReadFallback_ADictWithAnUnknownKeyOrAMissingKeyIsRefusedNamingTheKey(t *testing.T) {
	t.Parallel()

	withCost := starlark.NewDict(4)
	for key, value := range map[string]starlark.Value{"model": starlark.String("m"), "runner": starlark.String("oc-free"), "free": starlark.True, "cost": starlark.MakeInt(1)} {
		require.NoError(t, withCost.SetKey(starlark.String(key), value))
	}

	noRunner := starlark.NewDict(2)
	require.NoError(t, noRunner.SetKey(starlark.String("model"), starlark.String("m")))
	require.NoError(t, noRunner.SetKey(starlark.String("free"), starlark.True))

	_, err := workflow.ReadFallback(withCost)
	require.ErrorContains(t, err, "fallback.cost is not a key of the fallback")

	_, err = workflow.ReadFallback(noRunner)
	require.ErrorContains(t, err, "fallback.runner must be a non-blank text")
}
