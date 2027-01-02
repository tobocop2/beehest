package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheck_RefusesTheCallsThatNameTheirArgumentsWrongly(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, call, want string }{
		{"a value by position", `command(["x"])`, "command takes the argument run by name only. Write run = ... in the call"},
		{"gate timeout with no run", `gate(timeout = "30m")`, "gate: timeout limits the program in run, and the call gives no run. Add run = [...] to the call, or remove timeout"},
		{"gate host with no run", `gate(host = "build")`, "gate: host says where the program in run runs, and the call gives no run. Add run = [...] to the call, or remove host"},
		{"preflight stacked_on with no base", `preflight(stacked_on = "feat/parent")`, "preflight: stacked_on is read with base only. Add base = ... to the call, or remove stacked_on"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := checkText(t, "def main(item):\n    "+tc.call+"\n")

			require.Len(t, got, 1)
			assert.Contains(t, got[0], tc.want)
		})
	}
}
