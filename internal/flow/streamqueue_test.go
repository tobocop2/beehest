package flow

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// These tests cover the queue keyword stream and the stream that a child run records in its value.

// streamRunValue is the Starlark text of the value that a child of the stream `by` returns for an approved head. An empty `by` leaves the key out. `extra` is added to the dict as written.
func streamRunValue(by, extra string) string {
	value := `{"approved": True, "head": "0123456789012345678901234567890123456789", "pr": 7, "closes": ["21"]`
	if by != "" {
		value += `, "stream": "` + by + `"`
	}

	return value + extra + "}"
}

// streamQueueFlow runs a child that returns the value, then reads the queue as the stream `reader`, or as a one-stream reader when it is empty.
func streamQueueFlow(value, reader string) string {
	call := `name = "q"`
	if reader != "" {
		call += `, stream = "` + reader + `"`
	}

	return queueLoad + `def work(item):
    command(name = "w", run = ["w"])
    return ` + value + `

def main(item):
    gather(spawn(items = ["21"], entry = "work", name = "s"), name = "g", failure = "return")
    q = queue(` + call + `)
` + seenLine
}

func TestQueue_ARowOfAnotherStreamsRunIsReadyForTheMerger(t *testing.T) {
	t.Parallel()

	for _, row := range []struct{ name, value, reader, state string }{
		{"a one-stream round keeps a done row", streamRunValue("", ""), "", "done"},
		{"a run of the owner, with no stream, is done for the merger", streamRunValue("", ""), "land", "done"},
		{"the merger sees its own run done", streamRunValue("land", ""), "land", "done"},
		{"the building stream sees its own run done and awaiting the hand-off", streamRunValue("build", ""), "build", "done"},
		{"the merger sees the run of another stream ready", streamRunValue("build", ""), "land", "ready"},
		{"a one-stream reader ignores the stream of the value", streamRunValue("build", ""), "", "done"},
		{"the key of the stream matches whatever its case", strings.Replace(streamRunValue("build", ""), `"stream"`, `"Stream"`, 1), "land", "ready"},
		{"a stream that is not text is no stream", streamRunValue("", `, "stream": 5`), "land", "done"},
		{"a value that is not a dict has no stream", `"text"`, "land", "done"},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			h, _ := queueHarness(t, []model.Item{queueItem("21", model.SeverityP1)})
			_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, streamQueueFlow(row.value, row.reader)), modeOff())

			require.NoError(t, err, row.name)
			assert.Equal(t, []string{fmt.Sprintf("21:%s:P1:0", row.state), "free=2"}, seenBy(t, h), row.name)
		})
	}
}

func TestQueue_AHandedRowOnHoldIsHoldAndNeverReady(t *testing.T) {
	t.Parallel()

	h, q := queueHarness(t, []model.Item{queueItem("21", model.SeverityP1)})
	// The hold comes after the child started, as an owner puts it on an item that another stream handed over.
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "w" {
			q.hold("21", true)
		}

		return CommandOutput{}, nil
	}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, streamQueueFlow(streamRunValue("build", ""), "land")), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"21:hold:P1:0", "free=2"}, seenBy(t, h), "a held item of another stream is not offered to the merger")
}

func TestQueue_AnItemHeldWhenItsRunBeganIsHoldForAStreamReaderAndStoppedForAnother(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ reader, want string }{
		"a stream reader":   {`, stream = "land"`, "21|hold||0"},
		"a one-stream read": {"", "21|stopped|queue|9"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			held := queueItem("21", model.SeverityP1)
			held.Hold = true

			text := queueLoad + `def main(item):
    gather(spawn(items = ["21"], entry = "work", name = "s"), name = "g", failure = "return")
    q = queue(name = "q", hold = "hold"` + c.reader + `)
    command(name = "seen", run = ["seen"] + [r.item + "|" + r.state + "|" + r.stop_step + "|" + str(r.stop_code) for r in q.rows])

def work(item):
    command(name = "w", run = ["w"])
`
			h, _ := queueHarness(t, []model.Item{held})
			_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, text), modeOff())

			require.NoError(t, err)
			ran := h.commands.ranBy(testItem)
			require.Len(t, ran, 1)
			assert.Equal(t, []string{c.want}, strings.Fields(ran[0])[1:])
		})
	}
}

func TestQueue_ARowOfAnotherStreamHasNoValueToLand(t *testing.T) {
	t.Parallel()

	for reader, want := range map[string]string{"land": "None", "build": "7"} {
		t.Run(reader, func(t *testing.T) {
			t.Parallel()

			read := `    command(name = "value", run = ["value"] + [str(r.value["pr"] if r.value else r.value) for r in q.rows])` + "\n"
			text := strings.Replace(streamQueueFlow(streamRunValue("build", ""), reader), seenLine, read, 1)
			h, _ := queueHarness(t, []model.Item{queueItem("21", model.SeverityP1)})
			_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, text), modeOff())

			require.NoError(t, err)
			assert.Contains(t, h.commands.ran(), "value "+want, "a landing reads the value of a row, so a row of another stream cannot land")
		})
	}
}

func TestStreams_AStreamThatDoesNotMergeLandsNothing(t *testing.T) {
	t.Parallel()

	rows := `struct(item = "21", value = ` + streamRunValue("build", "") + `)`
	call := `",".join([r.item for r in approved_runs(struct(rows = [` + rows + `], free = 1), settings(facts(), "build"))]) + "|"`
	shown, err := shownOfItem(t, roundVars(streamsRound(nil)), call, testItem)
	require.NoError(t, err)

	landed, _, _ := strings.Cut(shown, "|")

	assert.Empty(t, strings.Trim(landed, `"`), "build does not merge, so nothing lands, whatever its rows name")
}

// streamOfChild returns the stream that _item_stream reads for the run item over the queue.
func streamOfChild(t *testing.T, vars map[string]any, queue *fakeQueue) string {
	t.Helper()

	shown, err := shownOfQueue(t, vars, `_item_stream(item, facts()) + "|"`, testItem, queue)
	require.NoError(t, err)

	got, _, _ := strings.Cut(shown, "|")

	return strings.Trim(got, `"`)
}

func TestStreams_AChildNamesTheStreamThatSelectsItsItem(t *testing.T) {
	t.Parallel()

	labeled := func(label string) *fakeQueue {
		item := queueItem(testItem, model.SeverityP1)
		item.Labels = []string{label}

		return &fakeQueue{items: []model.Item{item}}
	}

	itemsOfBuild := streamsRound(nil)
	streamsOf(t, itemsOfBuild)["build"] = map[string]any{"items": []any{testItem}}

	assert.Equal(t, "build", streamOfChild(t, roundVars(streamsRound(nil)), labeled("build")), "the label of the item is the label of the stream build")
	assert.Equal(t, "land", streamOfChild(t, roundVars(streamsRound(nil)), labeled("land")), "the label of the item is the label of the stream land")
	assert.Empty(t, streamOfChild(t, roundVars(streamsRound(nil)), labeled("other")), "no stream has this label")
	assert.Equal(t, "build", streamOfChild(t, roundVars(itemsOfBuild), labeled("other")), "a stream that lists the item owns it with no label")
	assert.Empty(t, streamOfChild(t, roundVars(roundSettings()), labeled("build")), "a round with no streams has no stream")
}

func TestStreams_AChildOfARoundWithNoStreamsReadsNoLabel(t *testing.T) {
	t.Parallel()

	queue := &fakeQueue{items: []model.Item{queueItem(testItem, model.SeverityP1)}}

	assert.Empty(t, streamOfChild(t, roundVars(roundSettings()), queue))
	assert.Empty(t, queue.labelsAsked, "a round with no streams makes no item read to find a stream")
}

// childKeys returns the keys of the value that the entry pipeline returned.
func childKeys(t *testing.T, result ItemResult) map[string]json.RawMessage {
	t.Helper()

	var keys map[string]json.RawMessage

	require.NoError(t, json.Unmarshal(result.Value, &keys))

	return keys
}

func TestStreams_ThePipelineOfAStreamsRoundReturnsTheStreamOfItsItem(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	item := queueItem(testItem, model.SeverityP1)
	item.Labels = []string{"build"}
	rig.h.queue = &fakeQueue{items: []model.Item{item}}
	rig.setRound("label", nil)
	rig.setRound("streams", map[string]any{"land": map[string]any{"label": "land"}, "build": map[string]any{"label": "build"}})
	rig.setRound("merge_stream", "land")

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved)
	assert.JSONEq(t, `"build"`, string(childKeys(t, result)["stream"]), "the child of the stream build writes build into its value, so the merger can tell whose run it is")
}

func TestStreams_ThePipelineOfARoundWithNoStreamsReturnsNoStreamAndReadsNoLabel(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err, "the rig has no queue, so a label read would fail the run")
	assert.True(t, childOf(t, result).Approved)
	assert.NotContains(t, childKeys(t, result), "stream", "a round with no streams leaves its value as it was")
}

func TestStreams_TheValueOfAChildCarriesItsStreamAndAOneStreamValueIsUnchanged(t *testing.T) {
	t.Parallel()

	shown, err := shownOf(t, roundVars(roundSettings()), `(_streamed({"item": "1"}, "build")["stream"] + "|" + str(len(_streamed({"item": "1"}, ""))) + "|" + str(len(_streamed({"item": "1"}, "build"))) + "|")`)
	require.NoError(t, err)

	assert.Contains(t, shown, `build|1|2|`, "a stream is written into the value as one more key, and no stream leaves the value as it was")
}

func TestQueue_AHeldStartWithNoHoldLeftIsReadyForAStreamReader(t *testing.T) {
	t.Parallel()

	held := queueItem("21", model.SeverityP1)
	held.Hold = true

	start := queueLoad + `def main(item):
    gather(spawn(items = ["21"], entry = "work", name = "s"), name = "g", failure = "return")

def work(item):
    command(name = "w", run = ["w"])
`
	read := queueLoad + `def main(item):
    q = queue(name = "q", hold = "hold", stream = "land")
    command(name = "seen", run = ["seen"] + [r.item + "|" + r.state for r in q.rows])
`
	h, queue := queueHarness(t, []model.Item{held})
	engine := h.engine(t)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, start), modeOff())
	require.NoError(t, err)

	queue.items[0].Hold = false

	_, err = engine.RunFile(testItem, testProject, writeFlow(t, read), modeOff())
	require.NoError(t, err)
	assert.Contains(t, h.commands.ran(), "seen 21|ready")
}

func TestStreams_AForeignReviewValueCarriesTheStreamOfItsItem(t *testing.T) {
	t.Parallel()

	rig, _, file := routeRig(t, "dev", "OPEN", foreignFindings)
	item := queueItem(testItem, model.SeverityP1)
	item.Labels = []string{"build"}
	rig.h.queue = &fakeQueue{items: []model.Item{item}}
	rig.setRound("label", nil)
	rig.setRound("streams", map[string]any{"land": map[string]any{"label": "land"}, "build": map[string]any{"label": "build"}})
	rig.setRound("merge_stream", "land")

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, "foreign", childOf(t, result).Reason)
	assert.JSONEq(t, `"build"`, string(childKeys(t, result)["stream"]))
}

func TestStreams_AStreamWithNoLabelMakesNoLabelRead(t *testing.T) {
	t.Parallel()

	vars := streamsRound(nil)
	streamsOf(t, vars)["land"] = map[string]any{"items": []any{"2"}}
	streamsOf(t, vars)["build"] = map[string]any{"items": []any{testItem}}
	queue := &fakeQueue{items: []model.Item{queueItem(testItem, model.SeverityP1)}}

	assert.Equal(t, "build", streamOfChild(t, roundVars(vars), queue))
	assert.Empty(t, queue.labelsAsked, "a blank label would read every open item")
}
