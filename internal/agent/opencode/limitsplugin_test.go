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

// pluginAnswer gives one input to the plugin of a launch, in node and with no OpenCode, and returns what the plugin printed and did.
func pluginAnswer(t *testing.T, kind, input string) string {
	t.Helper()

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on this machine")
	}

	// The name ends in .mjs, because node before 22.7 reads a .js file with no package.json as CommonJS.
	plugin := filepath.Join(t.TempDir(), "limits.mjs")
	launch := opencode.New().Plain(agent.LaunchInput{RunDir: "/run", Edits: true, Subagents: true})
	require.NoError(t, os.WriteFile(plugin, []byte(launch.Files["limits/index.js"]), 0o600))

	printed, err := exec.CommandContext(t.Context(), node, absolute(t, "testdata/limits-driver.mjs"), plugin, kind, input).CombinedOutput() //nolint:gosec // G204: node runs two files of this test
	require.NoError(t, err, string(printed))

	return string(printed)
}

// 2.x names at most 15 minutes in the decision, whatever the provider asked for.
func TestLimitsPlugin_In2xOnlyALimitEndsTheRetriesAndAnotherRefusalGetsAShortWait(t *testing.T) {
	t.Parallel()

	const (
		long, refused, short = `{"retry":true,"delay":900000}`, `{"retry":false}`, `{"retry":true,"delay":10000}`
		rate                 = `{"type":"provider.rate-limit","status":429}`
	)

	for name, tc := range map[string]struct{ err, decision, want string }{
		"429":                         {rate, long, refused},
		"503":                         {`{"type":"provider.internal","status":503}`, long, refused},
		"529":                         {`{"type":"provider.internal","status":529}`, long, refused},
		"500":                         {`{"type":"provider.internal","status":500}`, long, short},
		"a limit with no status":      {`{"type":"provider.rate-limit"}`, long, refused},
		"an error with no status":     {`{"type":"provider.internal"}`, long, short},
		"one minute":                  {rate, `{"retry":true,"delay":60000}`, refused},
		"just under one minute":       {rate, `{"retry":true,"delay":59999}`, `{"retry":true,"delay":59999}`},
		"500, just under one minute":  {`{"type":"provider.internal","status":500}`, `{"retry":true,"delay":59999}`, `{"retry":true,"delay":59999}`},
		"OpenCode gives up by itself": {`{"type":"provider.internal","status":500}`, refused, refused},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want+"\n", pluginAnswer(t, "retry", `{"error":`+tc.err+`,"decision":`+tc.decision+`}`))
		})
	}
}

// The retry event of 1.x has no status, so the long wait of an answer that is no limit must not reach OpenCode.
func TestLimitsPlugin_In1xOnlyALimitKeepsTheLongWaitOfTheAnswer(t *testing.T) {
	t.Parallel()

	const (
		hour  = `"retry-after":"3600"`
		words = " | the words of the provider | yes"
	)

	// The clock of the driver stands at 1000000, 16 minutes and 40 seconds after midnight.
	for name, tc := range map[string]struct{ status, headers, want string }{
		"429":                          {"429", hour, "429" + words + " | retry-after"},
		"402":                          {"402", hour, "402" + words + " | retry-after"},
		"503":                          {"503", hour, "503" + words + " | retry-after"},
		"529":                          {"529", hour, "529" + words + " | retry-after"},
		"500":                          {"500", hour, "500" + words},
		"401":                          {"401", hour, "401" + words},
		"500, one minute":              {"500", `"retry-after":"60"`, "500" + words},
		"500, just under one minute":   {"500", `"retry-after":"59"`, "500" + words + " | retry-after"},
		"500, in milliseconds":         {"500", `"retry-after-ms":"60000","retry-after":"60"`, "500" + words},
		"500, a short time wins":       {"500", `"retry-after-ms":"2000","retry-after":"3600"`, "500" + words + " | retry-after-ms | retry-after"},
		"500, a date":                  {"500", `"retry-after":"Thu, 01 Jan 1970 01:00:00 GMT"`, "500" + words},
		"500, a date that has passed":  {"500", `"retry-after":"Thu, 01 Jan 1970 00:00:00 GMT"`, "500" + words + " | retry-after"},
		"500, no time":                 {"500", `"retry-after":"soon"`, "500" + words + " | retry-after"},
		"an answer that is no refusal": {"200", hour, "200" + words + " | retry-after"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want+"\n", pluginAnswer(t, "answer", `{"status":`+tc.status+`,"headers":{"x-kept":"yes",`+tc.headers+`}}`))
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

			assert.Equal(t, tc.want, pluginAnswer(t, "event", `{"type":"session.status","properties":{"sessionID":"`+tc.session+`","status":`+tc.status+`}}`))
		})
	}
}
