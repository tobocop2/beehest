package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// refusedForOneHour runs one step of the real OpenCode against a provider that answers each call with the status, the header "retry-after: 3600" and the words.
func refusedForOneHour(t *testing.T, status int, said string) opencodeRun {
	t.Helper()
	requireOpenCode(t)

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(status)
		_, err := io.WriteString(w, `{"error":{"message":"`+said+`","type":"requests","code":"refused"}}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(refusing.Close)

	return runOpenCodeStep(t, openCodeRig(t, program), newScriptedModel(t, nil), providerConfig(t, refusing.URL, nil), &model.Sandbox{Network: []string{"127.0.0.1"}})
}

// The pinned OpenCode honors the retry-after header of a provider in full and prints nothing in that time. A step that let it wait would end at its time limit.
func TestRealOpenCode_ARateLimitOfOneHourEndsTheStepWithTheResetTimeAndNotAtItsTimeLimit(t *testing.T) {
	t.Parallel()

	const said = "Rate limit reached for requests per min. Please try again later."

	for name, status := range map[string]int{"429": http.StatusTooManyRequests, "503": http.StatusServiceUnavailable, "529": 529} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			started := time.Now()
			got := refusedForOneHour(t, status, said)

			require.Equal(t, agent.OutcomeLimited, got.result.Outcome, got.describe())
			require.NotNil(t, got.result.Limit, got.describe())
			assert.Equal(t, agent.LimitProvider, got.result.Limit.Kind)
			assert.Equal(t, said, got.result.Limit.Said)
			assert.WithinRange(t, got.result.Limit.ResetsAt, started.Add(time.Hour-time.Second), time.Now().Add(time.Hour), "the header said 3600 seconds")
			assert.NotEmpty(t, got.result.Session, "the step goes on in this session after the wait")
		})
	}
}

// OpenCode does its own retries, which take about a minute and a half, and then the step fails.
func TestRealOpenCode_AServerErrorThatNamesOneHourIsNoLimitAndFailsAfterTheRetries(t *testing.T) {
	t.Parallel()

	got := refusedForOneHour(t, http.StatusInternalServerError, "Something broke.")

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
	assert.Nil(t, got.result.Limit, got.describe())
	assert.Contains(t, got.result.Note, "Something broke.", got.describe())
}
