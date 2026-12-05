package flow

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// The queue library marks an issue that a pull request merged into the base closes as delivered, and offers it no more.

const queue1401Rows = queueLoad + `def main(item):
    q = queue(name = "q", BASEARG)
    command(name = "seen", run = ["seen"] + [r.item + "|" + r.state + "|" + str(r.delivered) for r in q.rows])
`

func queue1401Merged(t *testing.T, base string, items []model.Item, merged []model.MergedPull) (*harness, *fakeQueue) {
	t.Helper()

	h, q := queueHarness(t, items)
	q.mergedPulls = merged

	arg := `base = "` + base + `"`
	if base == "" {
		arg = `hold = "hold"`
	}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, strings.ReplaceAll(queue1401Rows, "BASEARG", arg)), modeOff())
	require.NoError(t, err)

	return h, q
}

func TestQueue_AnIssueThatAMergedPullRequestClosesIsDeliveredAndNotOffered(t *testing.T) {
	t.Parallel()

	held := queueItem("26", model.SeverityP1)
	held.Hold = true

	h, q := queue1401Merged(t, "integ",
		[]model.Item{queueItem("21", model.SeverityP1), queueItem("22", model.SeverityP1), queueItem("23", model.SeverityP1), queueItem("25", model.SeverityP1), held, queueItem("27", model.SeverityP1)},
		[]model.MergedPull{
			{Number: 31, Base: "integ", Closing: []model.IssueRef{"#21"}},
			{Number: 32, Base: "integ", Closing: nil},
			{Number: 33, Base: "feature", Closing: []model.IssueRef{"#23"}},
			{Number: 35, Base: "integ", Closing: []model.IssueRef{"acme/tools#25"}},
			{Number: 36, Base: "integ", Closing: []model.IssueRef{"#26"}},
		})

	assert.Equal(t, []string{"21|delivered|31", "22|ready|0", "23|ready|0", "25|ready|0", "26|delivered|36", "27|ready|0"}, seenBy(t, h))
	assert.Equal(t, []string{"integ"}, q.mergedBases, "one read of the merged pull requests, on the base of the queue")
}

func TestQueue_TheLowestMergedPullRequestIsTheDeliveryOfAnIssue(t *testing.T) {
	t.Parallel()

	h, _ := queue1401Merged(t, "integ", []model.Item{queueItem("21", model.SeverityP1)}, []model.MergedPull{
		{Number: 40, Base: "integ", Closing: []model.IssueRef{"#21"}},
		{Number: 31, Base: "integ", Closing: []model.IssueRef{"#21"}},
	})

	assert.Equal(t, []string{"21|delivered|31"}, seenBy(t, h))
}

func TestQueue_ACallWithNoBaseReadsNoMergedPullRequest(t *testing.T) {
	t.Parallel()

	h, q := queue1401Merged(t, "", []model.Item{queueItem("21", model.SeverityP1)}, []model.MergedPull{{Number: 31, Base: "integ", Closing: []model.IssueRef{"#21"}}})

	assert.Equal(t, []string{"21|ready|0"}, seenBy(t, h))
	assert.Empty(t, q.mergedBases, "no base names no integration branch, and the forge closes an issue on the default branch itself")
}

func TestQueue_AFailedReadOfTheMergedPullRequestsFailsTheCall(t *testing.T) {
	t.Parallel()

	h, q := queueHarness(t, []model.Item{queueItem("21", model.SeverityP1)})
	q.mergedErr = errFake

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, strings.ReplaceAll(queue1401Rows, "BASEARG", `base = "integ"`)), modeOff())

	require.ErrorIs(t, err, errFake)
	assert.Empty(t, h.commands.ranBy(testItem), "no row reached the file, and no guess was made")
}

func TestQueue_ADeliveredIssueLeavesAFailedAndAStoppedRowButNotARowOwedAReview(t *testing.T) {
	t.Parallel()

	items := []model.Item{queueItem("21", model.SeverityP1)}
	merged := []model.MergedPull{{Number: 31, Base: "integ", Closing: []model.IssueRef{"#21"}}}
	withBase := func(text string) string {
		return strings.ReplaceAll(text, `queue(name = "q")`, `queue(name = "q", base = "integ")`)
	}
	seen := func(text string) string {
		return strings.ReplaceAll(text, `r.item + ":" + r.state + ":" + r.severity + ":" + str(r.pr)`, `r.item + "|" + r.state`)
	}

	t.Run("failed", func(t *testing.T) {
		t.Parallel()

		h, q := queueHarness(t, items)
		q.mergedPulls = merged
		h.commands.before = func(_ context.Context, request CommandRequest) error {
			if request.Item == "21" {
				return errFake
			}

			return nil
		}

		_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, seen(withBase(endedChild))), modeOff())
		require.NoError(t, err)
		assert.Equal(t, []string{"21|delivered", "free=2"}, seenBy(t, h))
	})

	t.Run("stopped", func(t *testing.T) {
		t.Parallel()

		h, q := queueHarness(t, items)
		q.mergedPulls = merged
		stopAtLint(h)

		_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, withBase(strings.ReplaceAll(stoppedChild, "ROW", `r.item + "|" + r.state`))), modeOff())
		require.NoError(t, err)
		assert.Equal(t, []string{"21|delivered"}, seenBy(t, h))
	})

	t.Run("a foreign review owed another visit stays ready", func(t *testing.T) {
		t.Parallel()

		h, q := queueHarness(t, items)
		q.states = map[int]string{31: "MERGED"}
		q.mergedPulls = merged

		_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, seen(withBase(foreignChild("foreign", 31, openFinding)))), modeOff())
		require.NoError(t, err)
		assert.Equal(t, []string{"21|ready", "free=2"}, seenBy(t, h), "findings are open on the merged pull request, so the visit is owed before the row counts as delivered")
	})
}
