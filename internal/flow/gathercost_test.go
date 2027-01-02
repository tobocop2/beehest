package flow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// costLine makes the Starlark text of one cost of a result: the dollars, the estimate mark and the unknown mark.
const costLine = `
def line(r):
    return "%s estimated=%s unknown=%s" % (str(float(r.cost_usd)), r.cost_estimated, r.cost_unknown)
`

// waitingWorker is a parent that spawns one child with an agent, waits in a command, and reads the cost of the child with join.
func waitingWorker(join string) string {
	return costLine + `
def worker(item):
    agent(name = "a", prompt = "prompts/work.md", model = "m")

def main(item):
    runs = spawn(items = ["22"], entry = "worker", name = "fan")
    command(name = "wait", run = ["wait"])
` + join + `
    command(name = "after", run = ["after", line(r)])
`
}

// costHarness is a harness on database whose agents have a cap of 5 dollars for one run.
func costHarness(t *testing.T, database config.Database) *harness {
	t.Helper()

	h := newHarness(t)
	h.opts.MaxBudget = 5
	h.opts.Database = database

	if database.Postgres() {
		h.fresh(t)
	}

	return h
}

func TestGatherCost_AResultHoldsTheCostOfEachAttemptThatFailed(t *testing.T) {
	t.Parallel()

	joins := map[string]string{
		"gather": `    r = gather(runs, name = "fan", failure = "return").results[0]`,
		"gather twice": `    gather(runs, name = "first", failure = "return")
    r = gather(runs, name = "again", failure = "return").results[0]`,
		"first_of": `    r = first_of(runs = runs, name = "fan").outcome`,
	}

	for name, join := range joins {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
				t.Helper()

				h := costHarness(t, database)
				h.flowIs(t, costLine+`
def worker(item):
    agent(name = "a", prompt = "prompts/work.md", model = "m")

def main(item):
    runs = spawn(items = ["22"], entry = "worker", retries = 2, name = "fan")
`+join+`
    command(name = "after", run = ["after", line(r), str(r.attempts)])
`)
				inTurn(h, brokeAt(0.5), brokeAt(0.25), costing(0.125))
				engine := h.engine(t)

				_, err := engine.Run(testItem, testProject)

				require.NoError(t, err)
				assert.Equal(t, []string{"after 0.875 estimated=False unknown=False 3"}, h.commands.ranBy(testItem))
			})
		})
	}
}

func TestGatherCost_AResultHoldsTheCostOfAnAgentThatACancelStopped(t *testing.T) {
	t.Parallel()

	joins := map[string]string{
		"gather":   `    r = gather(runs, name = "fan", failure = "return").results[0]`,
		"first_of": `    r = first_of(runs = runs, name = "fan").outcome`,
	}

	for name, join := range joins {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
				t.Helper()

				h := costHarness(t, database)
				h.flowIs(t, waitingWorker(join))
				h.agents.hangAt = 1
				inTurn(h, agent.Result{Outcome: agent.OutcomeCancelled, Session: "sess-cut", Spend: agent.Spend{Cost: 2}})

				release := holdCommandsOf(h, testItem, "wait")
				engine := h.engine(t)
				client := h.client(t, testVersion)

				run := runInBackground(engine, testItem)
				waitOn(t, condition(func() bool { return h.agents.running() == 1 }))
				require.NoError(t, client.Cancel("22"))
				h.tick(t)
				waitOn(t, condition(func() bool { return rowsOfSession(t, engine, "sess-cut") == 1 }))
				close(release)
				require.NoError(t, receive(t, run).err)

				assert.Contains(t, h.commands.ranBy(testItem), "after 2.0 estimated=False unknown=False")

				view, err := client.Steps(runID("22", 1))
				require.NoError(t, err)
				t.Logf("status of the child: %+v", view.Spent)
			})
		})
	}
}

func TestGatherCost_AResultOfARunWhoseAgentStillRunsSaysThatAPartIsUnknown(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"return", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
				t.Helper()

				h := costHarness(t, database)
				h.flowIs(t, waitingWorker(`    r = gather(runs, timeout = "1s", on_timeout = "`+mode+`", name = "fan", failure = "return").results[0]`))
				h.agents.hangAt = 1

				release := holdCommandsOf(h, testItem, "wait")
				engine := h.engine(t)

				run := runInBackground(engine, testItem)
				waitOn(t, condition(func() bool { return h.agents.running() == 1 }))
				close(release)
				require.NoError(t, receive(t, run).err)

				assert.Contains(t, h.commands.ranBy(testItem), "after 0.0 estimated=False unknown=True")

				if mode == "return" {
					require.NoError(t, h.client(t, testVersion).Cancel("22"))
				}

				h.tick(t)
				waitOn(t, condition(func() bool { return h.agents.running() == 0 }))
			})
		})
	}
}

// rowsOfSession counts the spend rows of the session, on each database.
func rowsOfSession(t *testing.T, engine *Engine, session string) int {
	t.Helper()

	var rows int

	err := engine.ledger.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM spend WHERE session = '`+session+`'`).Scan(&rows)
	require.NoError(t, err)

	return rows
}

// holdCommandsOf holds each command of the item whose first word is word, until the test closes the channel that it returns.
func holdCommandsOf(h *harness, item, word string) chan struct{} {
	release := make(chan struct{})
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		if request.Item == item && len(request.Run) > 0 && request.Run[0] == word {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}

		return nil
	}

	return release
}
