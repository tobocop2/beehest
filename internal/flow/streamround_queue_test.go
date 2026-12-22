package flow

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// stubPipeline replaces the entry pipeline of the example with a child that records one command and returns the value of a run that no review judged. It writes the stream the way the real pipeline does.
const stubPipeline = `
def pipeline(item):
    command(name = "stub", run = ["stub", item.id])
    value = {"item": item.id, "head": "", "approved": False, "reason": "stub", "host_losses": 0, "pr": 0, "closes": [], "findings": []}

    return _streamed(value, _item_stream(item, facts()))
`

// streamRoundRig is a round of two streams over the item 1: land merges and build does not. Each selects its items by its tracker label, and the item carries the label build.
// The child of the round is the stub pipeline, so a pass spawns it and the rig runs no lane.
func streamRoundRig(t *testing.T) *roundRig {
	t.Helper()

	return streamRigOf(t, stubbedRound(t, stubPipeline))
}

// streamRigOf gives the round the two streams land and build, and gives each item the label build.
func streamRigOf(t *testing.T, rig *roundRig) *roundRig {
	t.Helper()

	rig.setRound("merge", nil)
	rig.setRound("label", nil)
	rig.setRound("items", nil)
	rig.setRound("streams", map[string]any{"land": map[string]any{"label": "land"}, "build": map[string]any{"label": "build"}})
	rig.setRound("merge_stream", "land")

	for i := range rig.q.items {
		rig.q.items[i].Labels = []string{"build"}
	}

	return rig
}

// stubbedRound is a round over the item 1 whose entry pipeline is the stub, so a pass spawns a child and the rig runs no lane.
func stubbedRound(t *testing.T, stub string) *roundRig {
	t.Helper()

	return stubbedRoundOf(t, "1", stub)
}

// stubbedRoundOf is stubbedRound over the items of the string.
func stubbedRoundOf(t *testing.T, items, stub string) *roundRig {
	t.Helper()

	rig := newRoundRig(t, items)

	text, err := os.ReadFile(rig.file)
	require.NoError(t, err)

	renamed := strings.Replace(string(text), "def pipeline(item):", "def _lane_pipeline(item):", 1)
	require.NotEqual(t, string(text), renamed)
	require.NoError(t, os.WriteFile(rig.file, []byte(renamed+stub), 0o600)) //nolint:gosec // the example copy that the rig made in its own temporary folder

	return rig
}

// runStream runs the passes of the stream over the base main and returns the number of children that the passes started so far.
func runStream(t *testing.T, rig *roundRig, stream string) int {
	t.Helper()

	engine := cmpEngine(t, rig)

	chain := rig.followKey(t, engine, model.StreamItem(stream, "main"), model.StreamKey(stream, "main"))
	require.NoError(t, chain.err)

	return len(commandsNamed(rig, "stub"))
}

// cmpEngine returns the engine of the last run of the rig, or a new one for the first run.
func cmpEngine(t *testing.T, rig *roundRig) *Engine {
	t.Helper()

	if rig.last == nil {
		rig.last = rig.engine(t)
	}

	return rig.last
}

func TestStreams_APassOfTheMergerStartsAnItemThatAnotherStreamRanAndAPassOfTheBuilderDoesNot(t *testing.T) {
	t.Parallel()

	rig := streamRoundRig(t)

	assert.Equal(t, 1, runStream(t, rig, "build"), "build starts the item that carries its label")
	assert.Equal(t, 1, runStream(t, rig, "build"), "a second pass of build finds its own run done and starts nothing")

	rig.q.items[0].Labels = []string{"land"}

	assert.Equal(t, 2, runStream(t, rig, "land"), "the label moved to land, and land starts the item that build ran: the row is ready for the stream that did not run it")
	assert.Equal(t, 2, runStream(t, rig, "land"), "a second pass of land finds its own run done and starts nothing")
}

// shortChain cuts the bound of the pass chain of the round file, so a stream that restarts one item on each pass ends the test in a few passes and not in 500.
func shortChain(t *testing.T, rig *roundRig) {
	t.Helper()

	text, err := os.ReadFile(rig.file)
	require.NoError(t, err)

	short := strings.Replace(string(text), "MAX_PASSES = 500", "MAX_PASSES = 8", 1)
	require.NotEqual(t, string(text), short)
	require.NoError(t, os.WriteFile(rig.file, []byte(short), 0o600)) //nolint:gosec // the example copy that the rig made in its own temporary folder
}

func TestStreams_AnItemThatTwoStreamsSelectBelongsToOneOfThemOnly(t *testing.T) {
	t.Parallel()

	land := map[string]any{"label": "land"}
	build := map[string]any{"label": "build"}

	for name, c := range map[string]struct {
		streams      map[string]any
		labels       []string
		owner, other string
	}{
		"the labels of the merger and of a builder":          {map[string]any{"land": land, "build": build}, []string{"build", "land"}, "land", "build"},
		"the items of the merger and the label of a builder": {map[string]any{"land": map[string]any{"items": []any{"1"}}, "build": build}, []string{"build"}, "land", "build"},
		"the items of a builder and the label of the merger": {map[string]any{"land": land, "build": map[string]any{"items": []any{"1"}}}, []string{"land"}, "land", "build"},
		"the labels of two builders":                         {map[string]any{"land": land, "build": build, "chores": map[string]any{"label": "chores"}}, []string{"chores", "build"}, "build", "chores"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := streamRoundRig(t)
			shortChain(t, rig)
			rig.setRound("streams", c.streams)
			rig.q.items[0].Labels = c.labels

			assert.Equal(t, 0, runStream(t, rig, c.other), "the stream that does not own the item starts nothing")
			assert.Equal(t, 1, runStream(t, rig, c.owner), "the owner starts the item once, and no later pass starts it again")
			assert.Equal(t, 1, runStream(t, rig, c.other), "the run of the owner gives the other stream no row")
		})
	}
}

func TestStreams_AListedItemThatAnotherStreamOwnsIsNamedSoWhenAStreamWaits(t *testing.T) {
	t.Parallel()

	rig := streamRoundRig(t)
	rig.setRound("streams", map[string]any{"land": map[string]any{"label": "land"}, "build": map[string]any{"items": []any{"1"}}})
	rig.q.items[0].Labels = []string{"land"}

	engine := cmpEngine(t, rig)
	_, err := rig.lastResult(engine, rig.followKey(t, engine, model.StreamItem("build", "main"), model.StreamKey("build", "main")))
	require.NoError(t, err)

	require.NotEmpty(t, rig.questions, "the stream waits")
	assert.Contains(t, rig.questions[len(rig.questions)-1], "item 1 is not in the queue of this stream: it is closed, or another stream owns it")
	assert.Empty(t, commandsNamed(rig, "stub"), "build starts nothing")
}

// followUpPipeline returns a foreign review with an open finding on the visit that the stub command calls review, and a filed follow-up on each other one.
const followUpPipeline = `
def pipeline(item):
    visit = command(name = "stub", run = ["stub", item.id]).stdout.strip()
    findings = [{"id": "f-1", "severity": "P1", "path": "a", "text": "b"}] if visit == "review" else []

    return {"item": item.id, "head": "", "approved": False, "reason": "foreign" if findings else "followed-up", "host_losses": 0, "pr": 7, "closes": [], "findings": findings}
`

func TestRound_AMergedForeignReviewWithOpenFindingsGetsItsSecondVisit(t *testing.T) {
	t.Parallel()

	rig := stubbedRound(t, followUpPipeline)
	rig.q.states = map[int]string{7: "MERGED"}

	var visits atomic.Int32

	inner := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] != "stub" {
			return inner(request)
		}

		if visits.Add(1) == 1 {
			return CommandOutput{Stdout: "review\n"}, nil
		}

		return CommandOutput{Stdout: "followup\n"}, nil
	}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Len(t, commandsNamed(rig, "stub"), 2, "the row is ready once its pull request merged, so the round starts a new attempt and does not reuse the review")
}
