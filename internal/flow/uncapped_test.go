package flow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// testUncapped is the text that the composition root gives an engine whose config sets no cap for a round.
const testUncapped = "Set a cap for the week."

// onBothStores runs test on a harness of each store.
func onBothStores(t *testing.T, test func(t *testing.T, h *harness)) {
	t.Helper()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			test(t, newOn(t))
		})
	}
}

// withoutRepository makes the project of h one with no repository, so that a round needs no git tree.
func withoutRepository(t *testing.T, h *harness) {
	t.Helper()

	h.repository = func(string) bool { return false }
	h.trees = &fakeTrees{dir: t.TempDir(), ensured: &ensureLog{}}
}

// assertNoRun checks that the store holds no run of item.
func assertNoRun(t *testing.T, engine *Engine, item string) {
	t.Helper()

	_, found, err := latestRun(viewOf(engine.ctx, engine.dir), item)
	require.NoError(t, err)
	assert.False(t, found, "the refused start of %s stored a run", item)
}

func TestUncappedRound_AStartOfARoundIsRefusedAtEveryEntryAndStoresNothing(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		withoutRepository(t, h)
		h.opts.UncappedRound = testUncapped
		file := writeFlow(t, bodyFlow("pass\n"))
		engine := h.engine(t)
		client := h.client(t, testVersion)

		for _, item := range []string{testRound, model.StreamItem("ui", testRoundBase)} {
			_, ran := engine.RunFile(item, testProject, file, modeOff())
			_, held := engine.RunFile(item, testProject, file, modeOff(), RunDebounce(time.Minute))
			_, joined := client.JoinRun(t.Context(), item, testProject, file, modeOff())
			checked := client.CheckStart(t.Context(), item, testProject, file, modeOff())

			for entry, err := range map[string]error{"run": ran, "debounce": held, "join": joined, "check": checked} {
				require.ErrorIs(t, err, ErrUncappedRound, "%s of %s", entry, item)
				require.ErrorContains(t, err, item+" was not started. "+testUncapped, entry)
			}

			assertNoRun(t, engine, item)
		}

		_, err := client.OpenRound(t.Context(), testRoundBase)
		require.ErrorIs(t, err, ledger.ErrNoRound, "no round opened")
	})
}

func TestUncappedRound_ARunOfOneItemStarts(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.opts.UncappedRound = testUncapped
	file := writeFlow(t, bodyFlow("pass\n"))

	_, err := h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
}

// askingRoundFlow is a round of three runs whose pass 1 waits for the owner.
const askingRoundFlow = `def main(item):
    p = round_pass()
    if p.number == 1:
        wait(name = "ask", question = "What now?")
    if p.number < 2:
        next_pass()
`

func TestUncappedRound_AnEngineGoesOnWithAnOpenRoundToItsLastPass(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		withoutRepository(t, h)
		h.flowIs(t, askingRoundFlow)
		first := h.engine(t)
		_, err := first.Run(testRound, testProject)
		require.NoError(t, err)
		require.True(t, waitUntil(func() bool { return stateOfRun(t, h.client(t, testVersion), passID(testRoundBase, 1, 1)) == runRunning }), "pass 1 opens")
		require.NoError(t, first.Shutdown(t.Context()))

		h.opts.UncappedRound = testUncapped
		second := h.engine(t)
		client := h.client(t, testVersion)
		require.NoError(t, client.CheckStart(t.Context(), testRound, testProject, writeFlow(t, askingRoundFlow), modeOff()), "a start joins the open pass")

		require.True(t, waitUntil(func() bool {
			_, answerErr := client.Answer(testRound, Reply{Text: "go on"})

			return answerErr == nil
		}), "pass 1 takes the answer")
		require.True(t, waitUntil(func() bool {
			pass, passErr := second.ledger.PassOf(t.Context(), testRoundBase, 1, 2)

			return passErr == nil && pass.State == ledger.PassState(runDone)
		}), "the round chains pass 2 and ends")
	})
}

func TestUncappedRound_AReplaceOfAnOpenRoundIsRefusedAndCancelsNothing(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		withoutRepository(t, h)
		openRoundRun(t, h)
		h.opts.UncappedRound = testUncapped
		client := h.client(t, testVersion)
		file := writeFlow(t, roundWaitFlow)

		_, joined := client.JoinRun(t.Context(), testRound, testProject, file, modeOff(), RunOnOpen(workflow.OnOpenReplace))
		checked := client.CheckStart(t.Context(), testRound, testProject, file, modeOff(), RunOnOpen(workflow.OnOpenReplace))

		require.ErrorIs(t, joined, ErrUncappedRound)
		require.ErrorIs(t, checked, ErrUncappedRound)
		assert.Equal(t, runRunning, stateOfRun(t, client, testRoundRun), "the open run is not canceled")
		assert.Equal(t, runRunning, stateOfRun(t, client, testChildRun), "its child is not canceled")
	})
}

func TestUncappedRound_ARestartOnANewBuildIsRefusedAndCancelsNothing(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		withoutRepository(t, h)
		require.NoError(t, openRoundRun(t, h).Shutdown(t.Context()))
		h.opts.UncappedRound = testUncapped
		client := h.client(t, otherVersion)

		err := client.RestartRound(t.Context(), testRoundBase)

		require.ErrorIs(t, err, ErrUncappedRound)
		assert.Equal(t, runRunning, stateOfRun(t, client, testRoundRun), "the stranded run stays open")
		assert.Equal(t, runRunning, stateOfRun(t, client, testChildRun), "its child stays open")
		require.NoError(t, h.client(t, testVersion).RestartRound(t.Context(), testRoundBase), "a run of this build is joined, so nothing starts")
	})
}

// shortRoundFlow opens a round with one child and ends, so the round stays open with no open run.
const shortRoundFlow = `def worker(item):
    command(name = "w", run = ["w"])

def main(item):
    gather(spawn(items = ["21"], entry = "worker", name = "fan"), name = "fan", failure = "return")
`

func TestUncappedRound_ARestartOrAForkOfARoundWhoseRunEndedIsRefused(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		withoutRepository(t, h)
		h.flowIs(t, shortRoundFlow)
		_, err := h.engine(t).Run(testRound, testProject)
		require.NoError(t, err)

		h.opts.UncappedRound = testUncapped
		client := h.client(t, testVersion)

		require.ErrorIs(t, client.RestartRound(t.Context(), testRoundBase), ErrUncappedRound)

		_, err = client.Fork(ForkRequest{Run: testRoundRun, Step: "fan"})
		require.ErrorIs(t, err, ErrUncappedRound)
		assert.ErrorContains(t, err, testRound+" was not started")
	})
}

func TestUncappedRound_AResumeOfAFailedRoundRunGoesOn(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		withoutRepository(t, h)
		h.flowIs(t, bodyFlow(`fail("no")`+"\n"))
		engine := h.engine(t)
		_, err := engine.Run(testRound, testProject)
		require.Error(t, err)

		h.opts.UncappedRound = testUncapped
		client := h.client(t, testVersion)

		_, err = resultOfHandle(t, engine.ctx, resumeRunOf(t, engine, client, testRound))

		require.ErrorContains(t, err, "no", "the resumed run runs its file again")
		require.NotErrorIs(t, err, ErrUncappedRound)
	})
}

// spawnRoundFlow has an item that starts a round, with the on_open word of the test in the call.
func spawnRoundFlow(onOpen string) string {
	return `def lane(item):
    pass

def main(item):
    spawn(items = ["` + testRound + `"], entry = "lane", on_open = "` + onOpen + `", name = "fan")
`
}

func TestUncappedRound_ASpawnOfARoundIsRefused(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		withoutRepository(t, h)
		h.opts.UncappedRound = testUncapped
		h.flowIs(t, spawnRoundFlow("join"))
		engine := h.engine(t)

		_, err := engine.Run(testItem, testProject)

		require.ErrorContains(t, err, testRound+" was not started. "+testUncapped)
		assertNoRun(t, engine, testRound)
	})
}

func TestUncappedRound_ASpawnThatReplacesAnOpenRoundIsRefusedAndCancelsNothing(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		withoutRepository(t, h)
		require.NoError(t, openRoundRun(t, h).Shutdown(t.Context()))
		h.opts.UncappedRound = testUncapped
		engine := h.engine(t)

		_, err := engine.RunFile(testItem, testProject, writeFlow(t, spawnRoundFlow("replace")), modeOff())

		require.ErrorContains(t, err, testRound+" was not started. "+testUncapped)
		client := h.client(t, testVersion)
		assert.Equal(t, runRunning, stateOfRun(t, client, testRoundRun), "the open round run is not canceled")
		assert.Equal(t, runRunning, stateOfRun(t, client, testChildRun), "its child is not canceled")
	})
}

// twoRunAgentFlow runs one agent step in each of the two runs of a round.
const twoRunAgentFlow = `def main(item):
    p = round_pass()
    agent(name = "a", prompt = "prompts/work.md", model = "m")
    if p.number == 0:
        next_pass()
`

// The run cap and the tree cap do not limit a round: each pass is a new run at the top of a new item tree, so each cap counts from 0 again. Only the sum of the week holds both passes.
func TestUncappedRound_TheRunCapAndTheTreeCapCountEachPassFromZero(t *testing.T) {
	t.Parallel()

	onBothStores(t, func(t *testing.T, h *harness) {
		t.Helper()

		h.opts.MaxRunBudget, h.opts.MaxTreeBudget = 5, 5
		h.agents.result = func(AgentRequest) agent.Result { return costing(4) }
		h.flowIs(t, twoRunAgentFlow)
		engine := h.engine(t)
		_, err := engine.Run(testRound, testProject)
		require.NoError(t, err)

		second := passID(testRoundBase, 1, 1)
		require.True(t, waitUntil(func() bool {
			pass, passErr := engine.ledger.PassOf(t.Context(), testRoundBase, 1, 1)

			return passErr == nil && pass.State == ledger.PassState(runDone)
		}), "pass 1 runs its agent although the two passes spend 8 dollars, above both caps of 5")

		for _, run := range []string{testRoundRun, second} {
			tree, _, err := engine.treeSpend(run)
			require.NoError(t, err)
			assert.InDelta(t, 4, tree.Cost, 1e-9, "the tree sum of %s", run)
		}

		week, _, err := engine.weekSpend(second)
		require.NoError(t, err)
		assert.InDelta(t, 8, week.Cost, 1e-9, "the sum of the week")
	})
}
