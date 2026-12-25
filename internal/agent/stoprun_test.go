package agent_test

import (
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

	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo $$ > " + filepath.Join(bin, "pid") + "\n" +
		"trap " + s.trap + " INT\n" +
		`echo '{"type":"system","subtype":"init","claude_code_version":"` + s.version + `","session_id":"s"}'` + "\n" +
		s.before +
		"while :; do sleep 0.1; done\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "claude"), script))

	var log strings.Builder

	start := time.Now()
	result := agent.Runner{}.Run(t.Context(), agent.Spec{
		Adapter: claude.New(nil), Prompt: "p", Dir: t.TempDir(), ConfigFolder: t.TempDir(), Log: &log, Timeout: stopTimeout,
		Env: map[string]string{"PATH": bin + ":/usr/bin:/bin"},
	})
	took := time.Since(start)

	raw, err := os.ReadFile(filepath.Join(bin, "pid")) //nolint:gosec // a path inside the test folder
	require.NoError(t, err)

	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)

	return result, log.String(), took, pid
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
