package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const claimLoad = "load(\"@beehest//claims.star\", \"claim_stop\")\n"

func TestClaimStop_TwoChecksOfOneRunBothReadTheBranch(t *testing.T) {
	t.Parallel()

	h, _ := readsHarness(t, noPullFake())
	engine := h.engine(t)
	text := claimLoad + bodyFlow(`a = claim_stop(name = "a", `+ownerLogins+`)
b = claim_stop(name = "b", `+ownerLogins+`)
`)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, text), modeOff())

	require.NoError(t, err)

	steps := stepNames(t, engine)
	assert.Contains(t, steps, "remote_branch:a#1")
	assert.Contains(t, steps, "remote_branch:b#2")
}

func TestQueue_TwoPassesAndTwoStoppedRowsReadEachClaimStopAgain(t *testing.T) {
	t.Parallel()

	h, _ := queueHarness(t, []model.Item{queueItem("21", model.SeverityP1), queueItem("22", model.SeverityP1)})
	h.preflight = &readsFake{facts: map[string]model.PullFacts{}, issues: map[string][]string{}}

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, queueLoad+`def work(item):
    item_stop(name = "c", step = "claim_stop:c", code = 8, reason = "STOP: recorded")

def main(item):
    gather(spawn(items = ["21", "22"], entry = "work", name = "s"), name = "g", failure = "return")
    queue(name = "q", hold = "hold"`+queue1401Own+`)
    q = queue(name = "q", hold = "hold"`+queue1401Own+`)
    command(name = "seen", run = ["seen"] + [r.item + "|" + r.state + "|" + r.stop_step for r in q.rows])
`), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"21|ready|", "22|ready|"}, seenBy(t, h))
}

func TestClaimStop_AnOpenRunThatPassedTheCheckReplaysWithNoBranchRead(t *testing.T) {
	t.Parallel()

	h, _ := readsHarness(t, noPullFake())
	// An older build recorded the read of the pull request and then the next step, with no branch read between them.
	file := onThisFileRun(t, h, claimLoad+"def main(item):\n    pr_read(name = \"a\")\n    wait(name = \"ask\", question = \"What now?\")\n")
	acc933Write(t, file, claimLoad+"def main(item):\n    claim_stop(name = \"a\", "+ownerLogins+")\n    wait(name = \"ask\", question = \"What now?\")\n")

	names := patchedAdopted(t, h, h.client(t, testVersion))

	assert.NotContains(t, names, "DBOS.patch-remote-branch", "a run that passed the check records no marker")
	assert.NotContains(t, names, "remote_branch:a#1")
}
