package flow

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// These tests cover the fields waiting and gave_place of run_read and of the rows of the queue.

// shownWaits reads the last runs of the items and shows each as its state, whether it waits and whether it gave its place back.
func shownWaits(t *testing.T, p *placeRig, ids ...string) []string {
	t.Helper()

	views, free, err := p.engine.lastRuns(ids, "")
	require.NoError(t, err)

	rows, listed := runReadOutputs(views, free)[runsField].([]listedRun)
	require.True(t, listed)

	var shown []string

	for _, row := range rows {
		switch {
		case row.GavePlace:
			shown = append(shown, row.State+" gave")
		case row.Waiting:
			shown = append(shown, row.State+" waits")
		default:
			shown = append(shown, row.State)
		}
	}

	return shown
}

func TestRunRead_AnItemThatWaitsForAPersonReadsAsWaitingAndAsOneThatGaveItsPlace(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		for gives, want := range map[int][]string{
			0: {"running waits", "running waits", "running", "none"},
			1: {"running gave", "running waits", "running", "none"},
			2: {"running gave", "running gave", "running", "none"},
		} {
			t.Run(name+"_max_waiting_"+strconv.Itoa(gives), func(t *testing.T) {
				t.Parallel()

				p := placeRigOn(newOn(t), 3, "22")
				p.h.opts.MaxWaiting = gives
				p.start(t, placeFlow(askText, []string{"21", "23"}, []string{"22"}))
				p.asksSoon(t, "21")
				p.asksSoon(t, "23")
				p.runsSoon(t, "22", "there are three places")

				got := shownWaits(t, p, "21", "23", "22", "24")
				if gives == 1 {
					// Which of the two gave its place is the order of the runs in the queue.
					slices.Sort(got[:2])
				}

				assert.Equal(t, want, got)

				p.answer(t, "21", "go")
				require.True(t, placeUntil(placeSoon, func() bool { return !p.asking("21") }))
				assert.NotContains(t, shownWaits(t, p, "21")[0], "waits", "an answered item waits no more")
				assert.NotContains(t, shownWaits(t, p, "21")[0], "gave")
			})
		}
	}
}

// waitingSeenFlow spawns item 21, which asks a person, reads the queue once the item asks, and shows the rows.
const waitingSeenFlow = queueLoad + `def asking(item):
    wait("go?", name = "ask")

def main(item):
    runs = spawn(items = ["21"], entry = "asking", name = "s0").runs
    command(name = "until", run = ["until"])
    q = queue(name = "q")
    command(name = "seen", run = ["seen"] + ["%s %s %s %s" % (r.item, r.state, r.waiting, r.gave_place) for r in q.rows])
    gather(runs, failure = "return", name = "g")
`

func TestRunRead_AResumeReadsTheRecordedWaitAndAReadOfAnOlderBuildReadsAsFalse(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ strip, want string }{
		"the record of the first read": {strip: "", want: "seen 21 running True True"},
		"a record with no field":       {strip: `,"waiting":true,"gave_place":true`, want: "seen 21 running False False"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.queue = &fakeQueue{items: []model.Item{queueItem("21", model.SeverityP1)}}
			p := placeRigOn(h, 1)
			fails := true
			before := h.commands.before
			h.commands.before = func(ctx context.Context, request CommandRequest) error {
				if request.Run[0] == "until" {
					placeUntil(placeSoon, func() bool { return p.asking("21") })
				}

				return before(ctx, request)
			}
			h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
				if request.Run[0] == "seen" && fails {
					fails = false

					return CommandOutput{}, errFake
				}

				return CommandOutput{}, nil
			}
			p.start(t, waitingSeenFlow)
			require.Error(t, receive(t, p.done))

			if c.strip != "" {
				require.Positive(t, stripRecords(t, h, c.strip))
			}

			require.NoError(t, p.client.ResumeOnThisFile(testItem))
			require.True(t, placeUntil(placeSoon, func() bool { return slices.Contains(h.commands.ran(), c.want) }), "ran %v", h.commands.ran())
		})
	}
}
