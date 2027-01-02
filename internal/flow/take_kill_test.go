package flow

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/inbox"
)

// killedTalkFlow sends one message to a child and takes one answer of the child. The last recv finds a message only when a message was stored or taken twice.
const killedTalkFlow = `def child(item):
    job = recv("job", timeout = "1m", name = "job")
    send(to = "parent", topic = "found", value = job.value, name = "tell")

def main(item):
    k = spawn(items = ["21"], entry = "child", name = "fan")
    send(to = k.runs[0], topic = "job", value = "x", name = "give")
    m = recv("found", timeout = "1m", name = "answer")
    again = recv("found", timeout = "2s", name = "again")
    gather(k, name = "all", failure = "return")
    command(name = "got", run = ["got", str(m.value), str(again.timed_out)])
`

// killAtStep is a trigger that kills the helper process inside the write of the record of a step, so the step did its work and has no record.
func killAtStep(name string) string {
	return `CREATE TRIGGER stopcost_1 BEFORE INSERT ON operation_outputs WHEN NEW.function_name = '` + name + `' BEGIN SELECT stopcost_kill(); END`
}

// sqlOnInbox runs one statement on the inbox file of the harness and makes the file first.
func sqlOnInbox(t *testing.T, h *harness, statement string) {
	t.Helper()

	box, err := inbox.Open(t.Context(), config.Database{}, h.opts.StateDir)
	require.NoError(t, err)
	require.NoError(t, box.Close())

	db, err := sql.Open("sqlite", filepath.Join(h.opts.StateDir, inbox.FileName)+"?_pragma=busy_timeout(30000)")
	require.NoError(t, err)

	defer func() { require.NoError(t, db.Close()) }()

	_, err = db.ExecContext(t.Context(), statement)
	require.NoError(t, err)
}

func TestTake_AKillAtEachWriteOfASendAndATakeLosesNoMessageAndGivesNoneTwice(t *testing.T) {
	t.Parallel()
	require.NoError(t, errStopCostKill)

	for name, arm := range map[string]func(*testing.T, *harness){
		"in the insert of the message": func(t *testing.T, h *harness) {
			t.Helper()
			sqlOnInbox(t, h, `CREATE TRIGGER stopcost_1 BEFORE INSERT ON messages BEGIN SELECT stopcost_kill(); END`)
		},
		"after the insert, before the record of the send": func(t *testing.T, h *harness) {
			t.Helper()
			execStopCost(t, h.opts.StateDir, killAtStep("send:give#1"))
		},
		"after the read, before the record of the take": func(t *testing.T, h *harness) {
			t.Helper()
			execStopCost(t, h.opts.StateDir, killAtStep(takeStep))
		},
		"after the record of the take": func(t *testing.T, h *harness) {
			t.Helper()
			execStopCost(t, h.opts.StateDir, killAtStep("recv:answer#1"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			arm(t, h)

			killed, out := runStopCostProcess(t, h, killedTalkFlow, "ok")
			require.True(t, killed, "the helper must be killed at the write; its output:\n%s", out)

			// The trigger stays in the store: it kills only the helper process.
			engine := h.engine(t)

			eventually(t, func() bool {
				last, found, err := latestRun(engine.store(), testItem)

				return err == nil && found && last.Status.Status == dbos.WorkflowStatusSuccess
			})
			assert.Equal(t, []string{"got x True"}, h.commands.ranBy(testItem))
		})
	}
}
