package flow

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

// A stop of a scope that hangs delays no other row: each stop here waits until both have started.
func TestGroups_KillAllStopsTheScopesOfAllRowsAtTheSameTime(t *testing.T) {
	t.Parallel()

	g := newGroups(t)

	var both sync.WaitGroup

	both.Add(2)

	g.stop = func(context.Context, string) error {
		both.Done()

		select {
		case <-inBackground(both.Wait):
		case <-time.After(soonBound):
			assert.Fail(t, "the stop of one scope waits for the end of the stop before it")
		}

		return nil
	}

	require.NoError(t, g.add(t.Context(), &attempt{id: "a"}, startSleeper(t), "beehest-a"))
	require.NoError(t, g.add(t.Context(), &attempt{id: "b"}, startSleeper(t), "beehest-b"))

	_, err := g.killAll(t.Context())

	require.NoError(t, err)
}

// psWithNoTable returns a PATH with a ps that gives a start time as the real one does, and no process table.
func psWithNoTable(t *testing.T) string {
	t.Helper()

	bin := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(bin, "ps"), "#!/bin/sh\nfor word; do [ \"$word\" = lstart= ] && PATH=/usr/bin:/bin exec ps \"$@\"; done\necho no process\n"))
	return bin + string(os.PathListSeparator) + "/usr/bin" + string(os.PathListSeparator) + "/bin"
}

func TestShutdownAndReap_LogTheProcessesThatAKillLeft(t *testing.T) {
	engine := idleEngine(t, newHarness(t))

	var logged bytes.Buffer

	engine.logger = newLogger(&logged, runRedactor(nil))
	t.Setenv("PATH", psWithNoTable(t))

	pid := startSleeper(t)
	started, err := proc.StartTime(t.Context(), pid)
	require.NoError(t, err)
	writeRow(t, engine.procs, pid, started)

	require.NoError(t, engine.reapLeft())
	requireDies(t, pid)
	require.NoError(t, engine.procs.add(t.Context(), &attempt{id: "a"}, startSleeper(t), ""))
	require.NoError(t, engine.Shutdown(t.Context()))

	assert.Contains(t, logged.String(), "stopped agent processes that a crashed worker left", "the kill that left a process still counts")
	assert.Contains(t, logged.String(), "processes of an agent that a crashed worker left may still run")
	assert.Contains(t, logged.String(), "processes of an agent may still run after the shutdown")
	assert.Equal(t, 2, strings.Count(logged.String(), "cannot tell whether the kill"), logged.String())
}

// A step goes on after the stop of its program, and the log of the engine names what the stop left.
func TestTrackJobs_AStopOfAProgramLogsWhatItLeft(t *testing.T) {
	engine := idleEngine(t, newHarness(t))

	var logged bytes.Buffer

	engine.logger = newLogger(&logged, runRedactor(nil))

	ctx, forget := engine.trackJobs(t.Context())
	defer forget()

	cmd := proc.GroupCommand(t.Context(), "sleep", []string{"60"}, t.TempDir())
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Wait() }) //nolint:errcheck // a killed program ends with an error
	t.Setenv("PATH", psWithNoTable(t))

	require.NoError(t, proc.KillGroupNoted(ctx, cmd))

	assert.Contains(t, logged.String(), "processes may still run after the stop of a step")
}

// An agent that stops a program of its own under the context of its phase logs what the stop left.
func TestRunAgent_AStopOfAProgramOfTheAgentLogsWhatItLeft(t *testing.T) {
	cmd := proc.GroupCommand(t.Context(), "sleep", []string{"60"}, t.TempDir())
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Wait() }) //nolint:errcheck // a killed program ends with an error

	engine := newProcEngine(t, agentFunc(func(ctx context.Context, _ AgentRequest) (agent.Result, error) {
		return agent.Result{Outcome: agent.OutcomeExited}, proc.KillGroupNoted(ctx, cmd)
	}))

	var logged bytes.Buffer

	engine.logger = newLogger(&logged, runRedactor(nil))
	t.Setenv("PATH", psWithNoTable(t))

	_, err := runAgentOf(t.Context(), engine, PhaseInput{Run: procRun, Item: testItem})

	require.NoError(t, err)
	assert.Contains(t, logged.String(), "processes may still run after the stop of a step")
}
