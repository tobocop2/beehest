package flow

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// queue1401Child ends item 21 with a recorded stop of the given step and code, then reads the queue. own is the text of the own keyword, or empty.
func queue1401Child(step string, code int, own string) string {
	return queueLoad + `def work(item):
    item_stop(name = "c", step = "` + step + `", code = ` + strconv.Itoa(code) + `, reason = "STOP: recorded")

def main(item):
    gather(spawn(items = ["21"], entry = "work", name = "s"), name = "g", failure = "return")
    q = queue(name = "q", hold = "hold"` + own + `)
    command(name = "seen", run = ["seen"] + [r.item + "|" + r.state + "|" + r.stop_step for r in q.rows])
`
}

const queue1401Own = `, own = {"logins": ["owner"]}`

func queue1401Run(t *testing.T, flowText string, facts model.PullFacts) (rows []string, fake *readsFake) {
	t.Helper()

	h, _ := queueHarness(t, []model.Item{queueItem("21", model.SeverityP1)})
	fake = &readsFake{facts: map[string]model.PullFacts{"21": facts}, issues: map[string][]string{}}
	h.preflight = fake

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, flowText), modeOff())
	require.NoError(t, err)

	return seenBy(t, h), fake
}

func TestQueue_AStoppedClaimRowIsReadAgainEachPass(t *testing.T) {
	t.Parallel()

	open := func(edit func(*model.PullFacts)) model.PullFacts {
		f := model.PullFacts{Number: 7, State: "OPEN", Author: "owner"}
		if edit != nil {
			edit(&f)
		}

		return f
	}

	for name, c := range map[string]struct {
		step string
		code int
		own  string
		pull model.PullFacts
		want string
	}{
		"draft stop, the pull request merged":                                             {"claim_stop:c", 8, "", model.PullFacts{Number: 7, State: "MERGED", Author: "owner"}, "21|ready|"},
		"draft stop, the pull request closed":                                             {"claim_stop:c", 8, "", model.PullFacts{Number: 7, State: "CLOSED", Author: "owner"}, "21|ready|"},
		"draft stop, the draft is ready for review":                                       {"claim_stop:c", 8, "", open(nil), "21|ready|"},
		"draft stop, the pull request is still a draft":                                   {"claim_stop:c", 8, "", open(func(f *model.PullFacts) { f.Draft = true }), "21|stopped|claim_stop:c"},
		"hold stop, the label is gone":                                                    {"claim_stop:c", 9, "", open(nil), "21|ready|"},
		"hold stop, the label is still on the pull request":                               {"claim_stop:c", 9, "", open(func(f *model.PullFacts) { f.Labels = []string{"hold"} }), "21|stopped|claim_stop:c"},
		"claimed stop, no own logins, pull request merged":                                {"claim_stop:c", 10, "", model.PullFacts{Number: 7, State: "MERGED", Author: "dev"}, "21|stopped|claim_stop:c"},
		"claimed stop, own logins, pull request merged":                                   {"claim_stop:c", 10, queue1401Own, model.PullFacts{Number: 7, State: "MERGED", Author: "dev"}, "21|ready|"},
		"claimed stop, own logins, pull request still of dev":                             {"claim_stop:c", 10, queue1401Own, open(func(f *model.PullFacts) { f.Author = "dev" }), "21|stopped|claim_stop:c"},
		"assigned stop, own logins, assignee gone":                                        {"claim_stop:c", 11, queue1401Own, open(nil), "21|ready|"},
		"assigned stop, own logins, assignee still on the pull":                           {"claim_stop:c", 11, queue1401Own, open(func(f *model.PullFacts) { f.Assignees = []string{"maint"} }), "21|stopped|claim_stop:c"},
		"branch stop, own logins, the branch is gone":                                     {"claim_stop:c", 13, queue1401Own, model.PullFacts{}, "21|ready|"},
		"branch stop, no own logins, the branch is not read":                              {"claim_stop:c", 13, "", model.PullFacts{}, "21|stopped|claim_stop:c"},
		"a stop of a command step, pull request merged":                                   {"command:lint#1", 2, "", model.PullFacts{Number: 7, State: "MERGED", Author: "owner"}, "21|stopped|command:lint#1"},
		"a claim_stop step with a code outside 8 to 11":                                   {"claim_stop:c", 5, "", model.PullFacts{Number: 7, State: "MERGED", Author: "owner"}, "21|stopped|claim_stop:c"},
		"a command step that exits 9, pull request merged":                                {"command:x#1", 9, "", model.PullFacts{Number: 7, State: "MERGED", Author: "owner"}, "21|stopped|command:x#1"},
		"a draft stop whose pull request now carries the hold label: another claim holds": {"claim_stop:c", 8, "", open(func(f *model.PullFacts) { f.Labels = []string{"hold"} }), "21|stopped|claim_stop:c"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rows, _ := queue1401Run(t, queue1401Child(c.step, c.code, c.own), c.pull)
			assert.Equal(t, []string{c.want}, rows)
		})
	}
}

func TestQueue_ARowReadAgainCostsOneReadOfThePullRequestAPass(t *testing.T) {
	t.Parallel()

	merged := model.PullFacts{Number: 7, State: "MERGED", Author: "owner"}

	_, claim := queue1401Run(t, queue1401Child("claim_stop:c", 8, ""), merged)
	assert.Equal(t, []string{"pull 21"}, claim.asked, "a claim stop reads the pull request of its item once")

	_, other := queue1401Run(t, queue1401Child("command:lint#1", 2, ""), merged)
	assert.Empty(t, other.asked, "a stop that is not a claim stop reads no pull request")
}

func TestQueue_AStoppedRowShowsTheCodeOfItsStop(t *testing.T) {
	t.Parallel()

	text := queueLoad + `def work(item):
    item_stop(name = "c", step = "claim_stop:c", code = 10, reason = "STOP: recorded")

def main(item):
    gather(spawn(items = ["21", "22"], entry = "work", name = "s"), name = "g", failure = "return")
    q = queue(name = "q")
    command(name = "seen", run = ["seen"] + [r.item + "|" + str(r.stop_code) for r in q.rows])
`
	h, _ := queueHarness(t, []model.Item{queueItem("21", model.SeverityP1), queueItem("23", model.SeverityP1)})
	h.preflight = &readsFake{facts: map[string]model.PullFacts{}, issues: map[string][]string{}}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, text), modeOff())
	require.NoError(t, err)
	assert.Equal(t, []string{"21|10", "23|0"}, seenBy(t, h), "a stopped row carries the code of the stop, and a row that is not stopped carries 0")
}

// queue1401HeldStart spawns item 21 while the tracker holds it, so its run stops at the start with the stop queue. It then runs the command clear, and reads the queue.
const queue1401HeldStart = queueLoad + `def main(item):
    gather(spawn(items = ["21"], entry = "work", name = "s"), name = "g", failure = "return")
    command(name = "clear", run = ["clear"])
    q = queue(name = "q", hold = "hold")
    command(name = "seen", run = ["seen"] + [r.item + "|" + r.state + "|" + r.stop_step + "|" + str(r.stop_code) for r in q.rows])

def work(item):
    command(name = "w", run = ["w"])
`

func TestQueue_TheStopOfAnItemHeldAtTheStartIsClearWhenTheHoldIsGone(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		release bool
		want    string
	}{
		"the hold is gone":        {true, "21|ready||0"},
		"the hold is still there": {false, "21|stopped|queue|9"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			held := queueItem("21", model.SeverityP1)
			held.Hold = true

			h, q := queueHarness(t, []model.Item{held})
			h.commands.before = func(_ context.Context, request CommandRequest) error {
				if c.release && len(request.Run) > 0 && request.Run[0] == "clear" {
					q.hold("21", false)
				}

				return nil
			}

			_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, queue1401HeldStart), modeOff())
			require.NoError(t, err)
			assert.Empty(t, h.commands.ranBy("21"), "the run stopped before its first step")
			ran := h.commands.ranBy(testItem)
			require.Len(t, ran, 2, "the clear command and the seen command")
			assert.Equal(t, []string{c.want}, strings.Fields(ran[1])[1:])
		})
	}
}
