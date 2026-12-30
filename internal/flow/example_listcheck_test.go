package flow

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// wrongOnce makes the first request with the marker write the outputs in bad over the ones of the rig.
func wrongOnce(rig *agentRig, marker string, bad map[string]string) {
	var seen atomic.Bool

	plain := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		done := plain(request)

		if strings.Contains(request.Prompt, marker) && seen.CompareAndSwap(false, true) {
			rig.putOutputs(request.OutputFile, bad)
		}

		return done
	}
}

func TestExampleList_AWrongUncausedListOfTheImplementLaneIsCorrectedInItsStep(t *testing.T) {
	t.Parallel()

	for name, list := range map[string]string{
		"a word":             "none",
		"no list":            `{"id":"a"}`,
		"a missing field":    `[{"id":"a"}]`,
		"a long wrong entry": `["` + longText + `"]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, file := exampleRig(t, approveAfter(1))
			rig, _ := uncausedRig(t, base, nil)
			wrongOnce(base, implementMarker, map[string]string{"report": "# Report", "uncaused": list, "hold": "", "pr_title": "a title", "pr_text": "a body"})

			_, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			require.Len(t, corrections(base), 1)
			assert.Contains(t, corrections(base)[0], "uncaused")
		})
	}
}

func TestExampleList_AWrongUncausedListOfAFixIsCorrectedInItsStep(t *testing.T) {
	t.Parallel()

	base, file := exampleRig(t, approveAfter(2))
	rig, _ := uncausedRig(t, base, nil)
	wrongOnce(base, fixMarker, map[string]string{"report": "# Report", "uncaused": "none", "hold": "", "resolved": "[]", "wontfix": "[]", "pr_title": "a title", "pr_text": "a body"})

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, corrections(base), 1)
	assert.Contains(t, corrections(base)[0], "the output uncaused of the fix lane is not valid JSON")
}

func TestExampleList_AWrongParkedListIsCorrectedInTheSettleStep(t *testing.T) {
	t.Parallel()

	for name, list := range map[string]string{
		"a word":          "none",
		"no list":         `{"id":"a"}`,
		"an id of a word": `[{"id":1,"title":"t","body":"b","found":"f","severity":"P2","operator":false}]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "changes" })
			rig.setRound("fix_rounds", oneFixRound)

			writer := newFakeWriter()
			rig.h.writer = writer
			plain := rig.h.agents.result
			rig.h.agents.result = func(request AgentRequest) agent.Result {
				done := plain(request)
				if strings.Contains(request.Prompt, settleMarker) {
					rig.putOutputs(request.OutputFile, map[string]string{"parked": parkedOne, "pr_title": "a title", "pr_text": "a body"})
				}

				return done
			}
			wrongOnce(rig, settleMarker, map[string]string{"parked": list, "pr_title": "a title", "pr_text": "a body"})

			done := pipelineInBackground(rig.h.engine(t), file)

			waitOn(t, ownerAsks(t, rig.h))
			require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))

			require.NoError(t, receive(t, done).err)
			assert.Len(t, writer.created, 1)
			require.Len(t, corrections(rig), 1)
			assert.Contains(t, corrections(rig)[0], "parked of the settle step")
		})
	}
}
