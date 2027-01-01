package flow

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// capRound is a round of lane_cap 1 over item 1 and the ready row 9, which the first queue read does not show, so a later pass finds 9 while the lane of 1 is open.
func capRound(t *testing.T, hold bool, change func(*roundRig)) *requeueRound {
	t.Helper()

	return startRequeue(t, "1 "+requeueReady, true, hold, func(rig *roundRig) {
		rig.setRound("lane_cap", json.Number("1"))
		rig.h.opts.MaxConcurrent = 3

		if change != nil {
			change(rig)
		}
	})
}

// passesAfterTheFirstLane waits until the round read its queue three times: the pass that started the lane of item 1, and two passes with that lane open.
func passesAfterTheFirstLane(t *testing.T, p *requeueRound) {
	t.Helper()

	require.True(t, requeueUntil(t, func() bool { return p.reads() >= 3 }), "the round reads the queue again while the lane is open")
}

// hasRun reports whether a pass spawned a run of the item. The spawn records the run before the pass ends, and the child can start its work later.
func hasRun(t *testing.T, p *requeueRound, item string) bool {
	t.Helper()

	infos, err := p.client.Status()
	require.NoError(t, err)

	return slices.ContainsFunc(infos, func(info RunInfo) bool { return strings.HasPrefix(info.ID, "item-"+item+"-") })
}

func TestExampleCap_APassStartsAtMostTheCapLessTheOpenLanes(t *testing.T) {
	t.Parallel()

	p := capRound(t, true, nil)

	passesAfterTheFirstLane(t, p)
	assert.False(t, hasRun(t, p, requeueReady), "the open lane of item 1 takes the one place of lane_cap")

	out, ended := p.finish(t)
	require.True(t, ended)
	require.NoError(t, out.err)
	assert.True(t, p.started(requeueReady), "the item starts once the lane of item 1 ended")
}

// injectStart adds lines to the start of the pipeline of an item, in the copy of the example of the rig.
func injectStart(t *testing.T, rig *roundRig, lines string) {
	t.Helper()

	const start = "def pipeline(item):\n"

	text, err := os.ReadFile(rig.file)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(text), start))
	require.NoError(t, os.WriteFile(rig.file, []byte(strings.Replace(string(text), start, start+lines, 1)), 0o600)) //nolint:gosec // the copy of the example in the test folder
}

// asksFirst makes the run of item 1 ask a person before its work, in the copy of the example of the rig.
func asksFirst(t *testing.T, maxWaiting int) func(*roundRig) {
	t.Helper()

	return func(rig *roundRig) {
		rig.h.opts.MaxWaiting = maxWaiting

		injectStart(t, rig, "    if item.id == \"1\":\n        wait(\"go?\", name = \"ask-first\")\n\n")
	}
}

// An answered lane goes on at once, so the open lanes can be above lane_cap until lanes end.
func TestExampleCap_AnAnsweredLaneGoesOnAboveTheCapUntilALaneEnds(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	working := make(chan string, 2)
	p := capRound(t, false, func(rig *roundRig) {
		rig.h.opts.MaxWaiting = 1
		injectStart(t, rig, "    if item.id == \"1\":\n        wait(\"go?\", name = \"ask-first\")\n        command(name = \"held\", run = [\"held\"])\n\n"+
			"    if item.id == \"9\":\n        command(name = \"held\", run = [\"held\"])\n\n")

		before := rig.h.commands.before
		rig.h.commands.before = func(ctx context.Context, request CommandRequest) error {
			if request.Run[0] != "held" {
				if before == nil {
					return nil
				}

				return before(ctx, request)
			}

			working <- request.Item

			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	})

	assert.Equal(t, requeueReady, receive(t, working), "the waiting lane of item 1 leaves room for item 9")
	require.True(t, requeueUntil(t, func() bool { return p.client.Reply("1", Reply{Text: "go"}) == nil }))
	assert.Equal(t, "1", receive(t, working), "the answered lane works while the lane of item 9 is open")

	close(release)

	out, ended := p.finish(t)
	require.True(t, ended)
	require.NoError(t, out.err)
}

func TestExampleCap_ALaneThatGaveItsPlaceBackWhileItWaitsLeavesRoomForANewItem(t *testing.T) {
	t.Parallel()

	p := capRound(t, false, asksFirst(t, 1))

	assert.True(t, requeueUntil(t, func() bool { return p.started(requeueReady) }), "the waiting lane of item 1 holds no place of lane_cap")

	require.True(t, requeueUntil(t, func() bool { return p.client.Reply("1", Reply{Text: "go"}) == nil }))
	out, ended := p.finish(t)
	require.True(t, ended)
	require.NoError(t, out.err)
}
