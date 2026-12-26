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

// The pinned OpenCode honors the retry-after header of a provider in full and prints nothing in that time. A step that let it wait would end at its time limit.
func TestRealOpenCode_ARateLimitOfOneHourEndsTheStepWithTheResetTimeAndNotAtItsTimeLimit(t *testing.T) {
	t.Parallel()
	requireOpenCode(t)

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	const said = "Rate limit reached for requests per min. Please try again later."

	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
		_, err := io.WriteString(w, `{"error":{"message":"`+said+`","type":"requests","code":"rate_limit_exceeded"}}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(refusing.Close)

	started := time.Now()
	got := runOpenCodeStep(t, openCodeRig(t, program), newScriptedModel(t, nil), providerConfig(t, refusing.URL, nil), &model.Sandbox{Network: []string{"127.0.0.1"}})

	require.Equal(t, agent.OutcomeLimited, got.result.Outcome, got.describe())
	require.NotNil(t, got.result.Limit, got.describe())
	assert.Equal(t, agent.LimitProvider, got.result.Limit.Kind)
	assert.Equal(t, said, got.result.Limit.Said)
	assert.WithinRange(t, got.result.Limit.ResetsAt, started.Add(time.Hour-time.Second), time.Now().Add(time.Hour), "the header said 3600 seconds")
	assert.NotEmpty(t, got.result.Session, "the step goes on in this session after the wait")
}
