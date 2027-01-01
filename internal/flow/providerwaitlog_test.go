package flow

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// providerWaitLines are the lines of the log that say that a run waits for a provider limit.
func providerWaitLines(out *safeBuffer) []string {
	out.mu.Lock()
	defer out.mu.Unlock()

	var lines []string

	for line := range strings.Lines(out.text.String()) {
		if strings.Contains(line, "the run waits for a provider limit") {
			lines = append(lines, line)
		}
	}

	return lines
}

func TestProviderWait_TheLogHasOneLineThatSaysWhatWaitsAndUntilWhen(t *testing.T) {
	t.Parallel()

	reset := limitReset.Add(20 * time.Millisecond)
	h := limitedHarness(t, limitReset)
	inTurn(h, refusedByProvider(reset, 0), exited)
	out := &safeBuffer{}

	_, err := loggedEngine(t, h, out).Run(testItem, testProject)

	require.NoError(t, err)

	lines := providerWaitLines(out)
	require.Len(t, lines, 1)

	for _, part := range []string{"level=WARN", "item=" + testItem, "run=item-", "login=" + testLogin, `limit="provider limit"`, "until=" + reset.Format(time.RFC3339)} {
		assert.Contains(t, lines[0], part)
	}

	assert.NotContains(t, lines[0], "tries=")
}

func TestProviderWait_OneBackoffOfManyWaitsIsOneLine(t *testing.T) {
	t.Parallel()

	h := limitedHarness(t, limitReset)
	inTurn(h, overloaded(), overloaded(), overloaded(), exited)
	out := &safeBuffer{}

	_, err := loggedEngine(t, h, out).Run(testItem, testProject)

	require.NoError(t, err)
	require.Len(t, h.agents.seen(), 4)

	lines := providerWaitLines(out)
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], "limit=overload")
	assert.Contains(t, lines[0], "tries=5")
}

func TestProviderWait_AMoveToTheFallbackWritesNoLine(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, fallbackCall)
	inTurn(h, agent.Result{Outcome: agent.OutcomeLimited, Session: "s1", Limit: &agent.Limit{Kind: agent.LimitRate, Window: "five_hour", ResetsAt: time.Now().Add(time.Hour)}}, exited)
	out := &safeBuffer{}

	_, err := loggedEngine(t, h, out).Run(testItem, testProject)

	require.NoError(t, err)
	require.Len(t, h.agents.seen(), 2, "the rerun on the fallback starts at once")
	assert.Empty(t, providerWaitLines(out))
}

func TestProviderWait_ARestartOfTheEngineWritesNoSecondLine(t *testing.T) {
	t.Parallel()

	onBothDatabases(t, "during_the_sleep", func(t *testing.T, h *harness) {
		t.Helper()

		h.flowIs(t, fixFlow)
		h.wall = func() time.Time { return limitReset }
		inTurn(h, refusedByProvider(limitReset.Add(3*time.Second), 0), exited)
		before, after := &safeBuffer{}, &safeBuffer{}

		first, err := NewEngine(t.Context(), h.opts, h.deps())
		require.NoError(t, err)

		first.logger = slog.New(slog.NewTextHandler(before, nil))
		require.NoError(t, first.Launch())

		done := runInBackground(first, testItem)

		waitOn(t, condition(func() bool { return len(providerWaitLines(before)) == 1 }))
		require.NoError(t, first.Shutdown(t.Context()))
		receive(t, done)

		loggedEngine(t, h, after)
		waitOn(t, condition(func() bool { return len(h.agents.seen()) == 2 }))

		assert.Len(t, providerWaitLines(before), 1)
		assert.Empty(t, providerWaitLines(after), "the wait goes on, so the new engine says nothing")
	})
}
