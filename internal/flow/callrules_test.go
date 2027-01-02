package flow

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

// checkedTexts is what beehest check workflow says about a workflow file with the body, with the builtins of the engine.
func checkedTexts(t *testing.T, body string) []string {
	t.Helper()

	registry, err := step.NewRegistry([]step.Module{StepModule()})
	require.NoError(t, err)

	found, _ := workflow.NewChecker(registry.Table()).Check(writeFlow(t, bodyFlow(body)))

	texts := make([]string, len(found))
	for i, one := range found {
		texts[i] = one.Text
	}

	return texts
}

func TestBuiltins_TheRunAndTheCheckRefuseACallWithOneText(t *testing.T) {
	t.Parallel()

	gatherNew := "Use failure = \"raise\" to stop this run when a run failed, or failure = \"return\" to read each outcome"

	cases := []struct{ name, call, want string }{
		{"agent by position", `agent("p", "m")`, "agent takes the argument prompt by name only. Write prompt = ... in the call"},
		{"command by position", `command(["x"])`, "command takes the argument run by name only. Write run = ... in the call"},
		{"gate by position", `gate(["x"])`, "gate takes the argument run by name only. Write run = ... in the call"},
		{"wait by a second position", `wait("q", "soon")`, "wait takes the argument timeout by name only. Write timeout = ... in the call"},
		{"env by a third position", `env("A", "b", "c")`, "env: got 3 arguments, want at most 2"},
		{"gather by a second position", `gather([], "raise")`, "gather takes the argument failure by name only. Write failure = ... in the call"},
		{"gate timeout with no run", `gate(timeout = "30m")`, "gate: timeout limits the program in run, and the call gives no run. Add run = [...] to the call, or remove timeout"},
		{"gate timeout with an empty run", `gate(run = [], timeout = "30m")`, "gate: timeout limits the program in run"},
		{"gate host with no run", `gate(host = "build")`, "gate: host says where the program in run runs, and the call gives no run. Add run = [...] to the call, or remove host"},
		{"preflight stacked_on with no base", `preflight(stacked_on = "feat/parent")`, "preflight: stacked_on is read with base only. Add base = ... to the call, or remove stacked_on"},
		{"command host that is no build host", `command(run = ["x"], host = "bulid")`, "command: host is \"bulid\". The only value is \"build\", the build host of the project. Write host = \"build\", or remove host"},
		{"gate host that is no build host", `gate(run = ["x"], host = "bulid")`, "gate: host is \"bulid\". The only value is \"build\""},
		{"gather with the old name", `gather([], fail = "return")`, "gather takes no argument fail. It is failure now. " + gatherNew},
		{"gather with neither", `gather([])`, "gather needs the `failure` keyword. Add failure = ... to the call. " + gatherNew},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			_, err := walkBody(t, h, c.call)

			require.ErrorContains(t, err, c.want)
			assert.Empty(t, h.commands.ran())

			// Starlark reports too many values at the run, and the check has its own text for that case.
			if c.name != "env by a third position" {
				assert.True(t, slices.ContainsFunc(checkedTexts(t, c.call), func(text string) bool { return strings.Contains(text, c.want) }),
					"the check says the same: %v", checkedTexts(t, c.call))
			}
		})
	}
}

// The check does not read the arguments of a splat, so the run alone refuses these calls, before any step.
func TestBuiltins_TheRunRefusesWhatTheCheckCannotSee(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, call, want string }{
		{"position", `command(*[["x"]])`, "command takes the argument run by name only. Write run = ... in the call"},
		{"command host", `command(**{"run": ["x"], "host": "bulid"})`, "command: host is \"bulid\""},
		{"gate host", `gate(**{"run": ["x"], "host": "bulid"})`, "gate: host is \"bulid\""},
		{"gate timeout with no run", `gate(**{"timeout": "30m"})`, "gate: timeout limits the program in run"},
		{"preflight stacked_on with no base", `preflight(**{"stacked_on": "feat/parent"})`, "preflight: stacked_on is read with base only"},
		{"gather with the old name", `gather(**{"runs": [], "fail": "return"})`, "gather takes no argument fail. It is failure now."},
		{"gather with neither", `gather(**{"runs": []})`, "gather needs the `failure` keyword. Add failure = ... to the call. Use failure = \"raise\""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			require.Empty(t, checkedTexts(t, c.call))

			_, err := walkBody(t, h, c.call)

			require.ErrorContains(t, err, c.want)
			assert.Empty(t, h.commands.ran())
		})
	}
}

func TestBuiltins_ACallInTheNewFormPassesTheCheck(t *testing.T) {
	t.Parallel()

	calls := []string{
		`gate(timeout = "", host = "")`,
		`gate(run = ["x"], host = "build", timeout = "30m")`,
		`command(run = ["x"], host = "")`,
		`command(run = ["x"], host = "build")`,
		`preflight(stacked_on = "", head = "")`,
		`preflight(stacked_on = "feat/parent", base = "main")`,
		`env("A", "b")`,
		`publish("k", 1)`,
		`sleep("1s")`,
		`gather([], failure = "raise")`,
		`gather([], failure = "return")`,
	}

	assert.Empty(t, checkedTexts(t, strings.Join(calls, "\n")))
}
