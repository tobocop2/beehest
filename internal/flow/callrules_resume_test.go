package flow

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	callRulesChild = "\ndef child(item):\n    command(run = [\"child\"], name = \"child\")\n"
	// callRulesOld is a workflow in the old form of its calls: a value by a position that takes a name only, and gather(fail = ...).
	callRulesOld = "def main(item):\n    command([\"first\"], name = \"first\")\n    done = gather(spawn(items = [\"21\"], entry = \"child\", name = \"fan\"), fail = \"return\", name = \"fan\")\n" +
		"    wait(name = \"ask\", question = \"Go?\")\n    command([\"after\", str(done.results[0].ok)], name = \"after\")\n" + callRulesChild
	// callRulesNew is callRulesOld in the new form.
	callRulesNew = "def main(item):\n    command(run = [\"first\"], name = \"first\")\n    done = gather(spawn(items = [\"21\"], entry = \"child\", name = \"fan\"), failure = \"return\", name = \"fan\")\n" +
		"    wait(name = \"ask\", question = \"Go?\")\n    command(run = [\"after\", str(done.results[0].ok)], name = \"after\")\n" + callRulesChild
)

// stoppedAtTheQuestion runs the file until a run shows a question and stops the engine. The status lists the child run too.
func stoppedAtTheQuestion(t *testing.T, h *harness, file string) {
	t.Helper()

	stopCtx, stop := context.WithCancel(t.Context())
	defer stop()

	engine, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, engine.Launch())

	client := h.client(t, testVersion)
	var stopped error

	ended := inBackground(func() { _, stopped = engine.RunFile(testItem, testProject, file, modeOff()) })

	soon(t, func() bool {
		rows, err := client.Status()

		return err == nil && slices.ContainsFunc(rows, func(row RunInfo) bool { return row.Question != "" })
	}, "a run shows a question")

	stop()
	require.NoError(t, engine.Shutdown(t.Context()))
	<-ended
	require.Error(t, stopped, "the run stopped with the engine")
}

// The record of a step holds no written form of its call, so a run that stopped before an upgrade replays on the file in the new form.
func TestResume_ARunGoesOnAfterItsAuthorWritesTheNewForm(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := writeFlow(t, callRulesNew)
	stoppedAtTheQuestion(t, h, file)
	expireLease(h)
	require.Equal(t, []string{"first", "child"}, h.commands.ran())

	client := h.client(t, testVersion)
	acc933Write(t, file, callRulesOld)
	require.ErrorContains(t, acc933Adopt(client, testItem), "command takes the argument run by name only. Write run = ... in the call", "the file in the old form moves no run")

	acc933Write(t, file, callRulesNew)
	require.NoError(t, acc933Adopt(client, testItem))

	engine := h.engine(t)
	done := acc933Last(t, engine, func(r run) bool {
		acc933Answer(client)

		return r.terminal() && stateOf(r.Status.Status) == runDone
	})
	assert.Equal(t, runDone, stateOf(done.Status.Status))
	assert.Equal(t, []string{"first", "child", "after True"}, h.commands.ran(), "no recorded step runs again")
}
