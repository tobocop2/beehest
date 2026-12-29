package agent_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/exectest"
)

const closingLine = `{"type":"result","subtype":"error_during_execution","is_error":true,"total_cost_usd":0.2232}`

// stopTimeout is the total limit that stops the stand-in of stoppedRun.
const stopTimeout = 2 * time.Second

// standIn is a claude that prints its init line with the version, then the lines of before, then waits with trap as its handler of SIGINT.
type standIn struct{ version, trap, before string }

// stoppedRun runs the stand-in until the total limit stops it. It returns the result, the log, the time that the run took and the pid of the stand-in.
func stoppedRun(t *testing.T, s standIn) (agent.Result, string, time.Duration, int) {
	t.Helper()

	var log strings.Builder

	start := time.Now()
	result, pid := runStandIn(t.Context(), t, s, agent.Spec{Timeout: stopTimeout, Log: &log})

	return result, log.String(), time.Since(start), pid
}

// runStandIn runs the stand-in under ctx with the limits and the log of spec. It returns the result and the pid of the stand-in.
func runStandIn(ctx context.Context, t *testing.T, s standIn, spec agent.Spec) (agent.Result, int) {
	t.Helper()
	exectest.TakeInterrupt()

	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo $$ > " + filepath.Join(bin, "pid") + "\n" +
		"trap " + s.trap + " INT\n" +
		`echo '{"type":"system","subtype":"init","claude_code_version":"` + s.version + `","session_id":"s"}'` + "\n" +
		s.before +
		"while :; do sleep 0.1; done\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "claude"), script))

	spec.Adapter, spec.Prompt, spec.Dir, spec.ConfigFolder = claude.New(nil), "p", t.TempDir(), t.TempDir()
	spec.Env = map[string]string{"PATH": bin + ":/usr/bin:/bin"}
	result := agent.Runner{}.Run(ctx, spec)

	raw, err := os.ReadFile(filepath.Join(bin, "pid")) //nolint:gosec // a path inside the test folder
	require.NoError(t, err)

	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)

	return result, pid
}

// cancelOn is a log that cancels the run when a write holds the text.
type cancelOn struct {
	strings.Builder
	text   string
	cancel context.CancelFunc
	at     time.Time
}

func (c *cancelOn) Write(data []byte) (int, error) {
	if c.at.IsZero() && strings.Contains(string(data), c.text) {
		c.at = time.Now()
		c.cancel()
	}

	return c.Builder.Write(data)
}

func TestRunner_ACancelledRunIsKilledWithNoInterrupt(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	log := &cancelOn{text: `"subtype":"init"`, cancel: cancel}
	result, _ := runStandIn(ctx, t, standIn{version: "2.1.358", trap: answers}, agent.Spec{Timeout: time.Minute, Log: log})

	assert.Equal(t, agent.OutcomeCancelled, result.Outcome, result.Note)
	assert.NotContains(t, log.String(), closingLine)
}

func TestRunner_ACancelDuringTheGraceOfALimitKillsTheCLIAtOnce(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	log := &cancelOn{text: "interrupted", cancel: cancel}
	_, pid := runStandIn(ctx, t, standIn{version: "2.1.358", trap: `'echo interrupted'`}, agent.Spec{Timeout: stopTimeout, Log: log})

	require.False(t, log.at.IsZero(), "the limit sent the interrupt")
	assert.Less(t, time.Since(log.at), 3*time.Second, "the grace is 5 seconds, and the cancel cuts it")
	assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }, 10*time.Second, 50*time.Millisecond)
}

func TestRunner_AnIdleLimitAndAContextCapSendTheInterrupt(t *testing.T) {
	t.Parallel()

	full := `echo '{"type":"assistant","message":{"id":"m","content":[],"usage":{"input_tokens":90}},"parent_tool_use_id":null}'` + "\n"

	for name, c := range map[string]struct {
		before string
		spec   agent.Spec
		want   agent.Outcome
	}{
		"idle_limit":  {spec: agent.Spec{IdleTimeout: stopTimeout}, want: agent.OutcomeIdle},
		"context_cap": {before: full, spec: agent.Spec{Timeout: time.Minute, MaxContextPercent: 50, ContextWindow: 100}, want: agent.OutcomeContextCap},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var log strings.Builder

			c.spec.Log = &log
			result, _ := runStandIn(t.Context(), t, standIn{version: "2.1.358", trap: answers, before: c.before}, c.spec)

			assert.Equal(t, c.want, result.Outcome, result.Note)
			assert.Equal(t, agent.ClosedWithCost, result.Closing)
		})
	}
}

// answers is the trap of a CLI that writes its closing line and exits.
const answers = `'echo '\''` + closingLine + `'\''; exit 0'`

func TestRunner_ATimedOutRunOfACLIThatReportsOnAnInterruptKeepsItsClosingCostLine(t *testing.T) {
	t.Parallel()

	result, log, _, _ := stoppedRun(t, standIn{version: "2.1.346", trap: answers})

	assert.Equal(t, agent.OutcomeTimedOut, result.Outcome, result.Note)
	assert.Contains(t, log, closingLine)
	assert.Equal(t, agent.ClosedWithCost, result.Closing)
}

func TestRunner_AStoppedRunOfAnOlderCLIIsKilledAtOnce(t *testing.T) {
	t.Parallel()

	result, log, _, _ := stoppedRun(t, standIn{version: "2.1.345", trap: answers})

	assert.Equal(t, agent.OutcomeTimedOut, result.Outcome, result.Note)
	assert.NotContains(t, log, closingLine)
	assert.Equal(t, agent.ClosedWithoutCost, result.Closing)
}

func TestRunner_ACostFromBeforeTheStopDoesNotCloseAStoppedRun(t *testing.T) {
	t.Parallel()

	earlier := `echo '{"type":"result","subtype":"success","total_cost_usd":0.1131}'` + "\n"

	result, _, _, _ := stoppedRun(t, standIn{version: "2.1.358", trap: `'exit 0'`, before: earlier})

	assert.Equal(t, agent.OutcomeTimedOut, result.Outcome, result.Note)
	assert.Equal(t, agent.ClosedWithoutCost, result.Closing)
}

func TestRunner_ACLIThatIgnoresTheInterruptIsKilledAfterTheGrace(t *testing.T) {
	t.Parallel()

	result, _, took, pid := stoppedRun(t, standIn{version: "2.1.358", trap: `''`})

	assert.Equal(t, agent.OutcomeTimedOut, result.Outcome, result.Note)
	assert.GreaterOrEqual(t, took, stopTimeout+4*time.Second, "the total limit, then the grace")
	assert.Less(t, took, 20*time.Second)
	assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }, 10*time.Second, 50*time.Millisecond, "no process stays after the stop")
}

func TestRunner_ARunThatExitsOnItsOwnIsNotStopped(t *testing.T) {
	t.Parallel()

	result, _, _, _ := stoppedRun(t, standIn{version: "2.1.358", trap: answers, before: "exit 0\n"})

	assert.Equal(t, agent.OutcomeExited, result.Outcome, result.Note)
	assert.Equal(t, agent.NotStopped, result.Closing)
}
