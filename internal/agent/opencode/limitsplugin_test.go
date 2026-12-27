package opencode_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/opencode"
)

// pluginAnswer sends one event to the plugin of a launch, in node and with no OpenCode, and returns what the plugin printed and did.
func pluginAnswer(t *testing.T, version, event string) string {
	t.Helper()

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on this machine")
	}

	// The name ends in .mjs, because node before 22.7 reads a .js file with no package.json as CommonJS.
	plugin := filepath.Join(t.TempDir(), "limits.mjs")
	launch := opencode.New().Plain(agent.LaunchInput{RunDir: "/run", Edits: true, Subagents: true})
	require.NoError(t, os.WriteFile(plugin, []byte(launch.Files["limits/index.js"]), 0o600))

	printed, err := exec.CommandContext(t.Context(), node, absolute(t, "testdata/limits-driver.mjs"), plugin, version, event).CombinedOutput() //nolint:gosec // G204: node runs two files of this test
	require.NoError(t, err, string(printed))

	return string(printed)
}

func TestLimitsPlugin_In2xItRefusesARetryAfterAWaitOfOneMinuteOrMore(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ decision, want string }{
		"15 minutes, the longest wait of 2.x": {`{"retry":true,"delay":900000}`, `{"retry":false}`},
		"one minute":                          {`{"retry":true,"delay":60000}`, `{"retry":false}`},
		"just under one minute":               {`{"retry":true,"delay":59999}`, `{"retry":true,"delay":59999}`},
		"OpenCode gives up by itself":         {`{"retry":false}`, `{"retry":false}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want+"\n", pluginAnswer(t, "2.x", `{"decision":`+tc.decision+`}`))
		})
	}
}

func TestLimitsPlugin_In1xItPrintsTheErrorLineAndEndsTheSessionThatWaitsOneMinuteOrMore(t *testing.T) {
	t.Parallel()

	const line = `{"type":"error","timestamp":1000000,"sessionID":"ses_main","error":{"type":"provider.rate-limit","message":"slow down","retryAfterMs":60000}}` + "\n"

	// The clock of the driver stands at 1000000.
	for name, tc := range map[string]struct{ session, status, want string }{
		"one minute":               {"ses_main", `{"type":"retry","message":"slow down","next":1060000}`, line + "aborted ses_main\n"},
		"one minute in a subagent": {"ses_child", `{"type":"retry","message":"slow down","next":1060000}`, "aborted ses_child\n"},
		"just under one minute":    {"ses_main", `{"type":"retry","message":"slow down","next":1059999}`, ""},
		"a session that works":     {"ses_main", `{"type":"busy"}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, pluginAnswer(t, "1.x", `{"type":"session.status","properties":{"sessionID":"`+tc.session+`","status":`+tc.status+`}}`))
		})
	}
}
