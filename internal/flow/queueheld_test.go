package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// These tests cover the queue rule for an item that another person holds.

// assignedItem is an item as a tracker lists it. all are the assignees, and others are the ones that are not the account of the tracker.
func assignedItem(id, all, others string) model.Item {
	item := queueItem(id, model.SeverityP1)
	item.Assignee, item.HeldBy = all, others

	return item
}

// heldSeenFlow reads the queue with the arguments and shows the state, the stop code and the stop reason of the one row.
func heldSeenFlow(arguments string) string {
	return queueLoad + `def main(item):
    row = queue(name = "q", hold = "hold"` + arguments + `).rows[0]
    command(name = "seen", run = ["seen", "%s %d %s" % (row.state, row.stop_code, row.stop_reason)])
`
}

func TestQueue_AnItemThatAnotherPersonHoldsIsNotReady(t *testing.T) {
	t.Parallel()

	const (
		own   = `, own = {"logins": ["ann"]}`
		comma = `, own = {"logins": ["Doe, Jane"]}`
	)

	held := assignedItem("21", "bob", "bob")
	held.Hold = true

	for name, c := range map[string]struct {
		item      model.Item
		arguments string
		want      string
	}{
		"one_other_person":                         {assignedItem("21", "bob", "bob"), "", "hold 11 assigned to bob"},
		"two_other_persons":                        {assignedItem("21", "bob,carol", "bob,carol"), "", "hold 11 assigned to bob,carol"},
		"another_person_with_own_logins_given":     {assignedItem("21", "bob", "bob"), own, "hold 11 assigned to bob"},
		"the_account_shares_it_with_another":       {assignedItem("21", "bob,ann", "bob"), "", "hold 11 assigned to bob"},
		"an_own_login_shares_it_with_another":      {assignedItem("21", "bob,Ann", "bob,Ann"), own, "hold 11 assigned to bob"},
		"an_own_login_listed_first":                {assignedItem("21", "ann,bob", "ann,bob"), own, "hold 11 assigned to bob"},
		"a_login_that_holds_an_own_login":          {assignedItem("21", "joann", "joann"), own, "hold 11 assigned to joann"},
		"an_id_that_the_tracker_cannot_name":       {assignedItem("21", "m-unlisted", "m-unlisted"), "", "hold 11 assigned to m-unlisted"},
		"control_no_assignee":                      {assignedItem("21", "", ""), "", "ready 0 "},
		"control_the_account_of_the_tracker":       {assignedItem("21", "ann", ""), "", "ready 0 "},
		"control_an_own_login_in_another_case":     {assignedItem("21", "Ann", "Ann"), own, "ready 0 "},
		"control_an_own_login_written_in_capitals": {assignedItem("21", "ann", "ann"), `, own = {"logins": ["Ann"]}`, "ready 0 "},
		"control_a_hold_label_gives_no_code":       {held, "", "hold 0 "},
		"a_name_with_a_comma_that_is_not_own":      {assignedItem("21", "Roe, Richard", "Roe, Richard"), comma, "hold 11 assigned to Roe, Richard"},
		"control_an_own_name_with_a_comma":         {assignedItem("21", "Doe, Jane", "Doe, Jane"), comma, "ready 0 "},
		"control_an_own_name_with_a_comma_in_caps": {assignedItem("21", "DOE, Jane", "DOE, Jane"), comma, "ready 0 "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, _ := queueHarness(t, []model.Item{c.item})

			_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, heldSeenFlow(c.arguments)), modeOff())

			require.NoError(t, err)
			assert.Equal(t, []string{"seen " + c.want}, h.commands.ranBy(testItem))
		})
	}
}

func TestQueue_AnItemThatAnotherPersonHoldsKeepsTheRowOfItsRun(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ work, reader, want string }{
		"a done run":                            {"    return " + streamRunValue("", ""), "", "done"},
		"a done run that is owed to the reader": {"    return " + streamRunValue("build", ""), `, stream = "land"`, "ready"},
		"a failed run":                          {`    fail("broken")`, "", "failed"},
		"a stopped run":                         {`    command(name = "lint", run = ["lint"], stop_on_rc = [2])`, "", "stopped"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, _ := queueHarness(t, []model.Item{assignedItem("21", "bob", "bob")})
			stopAtLint(h)
			file := queueLoad + "def work(item):\n" + c.work + `

def main(item):
    gather(spawn(items = ["21"], entry = "work", name = "s"), name = "g")
    q = queue(name = "q"` + c.reader + `)
    command(name = "seen", run = ["seen", q.rows[0].state])
`

			_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, file), modeOff())

			require.NoError(t, err)
			assert.Equal(t, []string{"seen " + c.want}, h.commands.ranBy(testItem))
		})
	}
}

// A run that stopped on a held item, and whose hold is gone, is read again. Another person holds the item now.
func TestQueue_AStoppedRowThatClearsIsHeldForTheOtherPerson(t *testing.T) {
	t.Parallel()

	item := assignedItem("21", "bob", "bob")
	item.Hold = true
	h, q := queueHarness(t, []model.Item{item})
	q.afterFirstRead = func(q *fakeQueue) { q.hold("21", false) }

	file := queueLoad + `def work(item):
    command(name = "w", run = ["w"])

def main(item):
    gather(spawn(items = ["21"], entry = "work", name = "s"), name = "g")
    row = queue(name = "q").rows[0]
    command(name = "seen", run = ["seen", "%s %d %s" % (row.state, row.stop_code, row.stop_reason)])
`

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, file), modeOff())

	require.NoError(t, err)
	assert.Empty(t, h.commands.ranBy("21"), "the child stopped at its start")
	assert.Equal(t, []string{"seen hold 11 assigned to bob"}, h.commands.ranBy(testItem))
}

// The swarm example names OWNER_LOGIN as its own login, so an issue of the owner is ready when the tracker token is the token of a bot.
func TestExampleSwarm_AnItemOfTheOwnerLoginIsReadyAndAnItemOfAnotherPersonIsNot(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	require.NoError(t, os.CopyFS(folder, os.DirFS(filepath.Join("..", "..", "examples", "swarm"))))

	file := filepath.Join(folder, "workflow.star")
	text := string(mustRead(t, file))
	require.Equal(t, 1, strings.Count(text, "def main(item):"))

	// The copy renames main to parent and adds a main that does the queue read of the swarm over two items.
	text = strings.Replace(text, "def main(item):", "def parent(item):", 1) + `
def main(item):
    swarm = new_swarm()
    for i in ["21", "22"]:
        swarm.kind[i] = TASK
        swarm.prio[i] = "P1"
    command(name = "seen", run = ["seen", ",".join(read_ready(swarm, "q").ready)])
`
	require.NoError(t, os.WriteFile(file, []byte(text), 0o600))

	h, _ := queueHarness(t, []model.Item{assignedItem("21", "owner", "owner"), assignedItem("22", "bob", "bob")})
	h.opts.Env = map[string]string{"OWNER_LOGIN": "owner"}

	_, err := h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"seen 21"}, h.commands.ranBy(testItem))
}

func TestQueue_AnItemThatAnotherPersonHoldsAndAMergedPullRequestDeliversStaysDelivered(t *testing.T) {
	t.Parallel()

	h, _ := queue1401Merged(t, "integ", []model.Item{assignedItem("21", "bob", "bob")}, []model.MergedPull{{Number: 31, Base: "integ", Closing: []model.IssueRef{"#21"}}})

	assert.Equal(t, []string{"21|delivered|31"}, seenBy(t, h))
}

// The control: the review of a pull request of another person does not depend on who holds the issue.
func TestQueue_AnItemOfAnotherPersonWithAnOpenPullRequestStaysReadyForItsReview(t *testing.T) {
	t.Parallel()

	h, _ := queueHarness(t, []model.Item{assignedItem("21", "bob", "bob")}, queuePull(t, 8, "21"))

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, queueFlow(`name = "q"`)), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"21:ready:P1:8", "free=2"}, seenBy(t, h))
}

// The control: `beehest run <item>` starts an item that another person holds.
func TestRunFile_AnItemThatAnotherPersonHoldsStartsWhenAPersonNamesIt(t *testing.T) {
	t.Parallel()

	h, _ := queueHarness(t, []model.Item{assignedItem(testItem, "bob", "bob")})

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, "def main(item):\n    command(name = \"w\", run = [\"w\"])\n"), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"w"}, h.commands.ranBy(testItem))
}

func TestRound_AnItemThatAnotherPersonHoldsStartsNoChild(t *testing.T) {
	t.Parallel()

	rig := idleRig(t, idleItem, assignedItem(idleItem, "bob", "bob"))

	_, err := rig.run(t)
	require.NoError(t, err)

	assert.Empty(t, startedChildren(rig), "the round starts no work on the item of another person")
	require.NotEmpty(t, rig.questions)
	assert.Contains(t, rig.questions[0], "Listed item "+idleItem+" is on hold")
}

// A run that an older build recorded holds item_list rows with no held_by field. Its replay reads them as items that nobody else holds.
func TestQueue_ARecordedReadWithNoHolderFieldReplaysAsReady(t *testing.T) {
	t.Parallel()

	h, _ := queueHarness(t, []model.Item{assignedItem("21", "bob", "bob")})
	h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == "stop" {
			return CommandOutput{}, errFake
		}

		return CommandOutput{}, nil
	}

	file := writeFlow(t, queueLoad+`def main(item):
    q = queue(name = "q")
    command(name = "stop", run = ["stop"])
    command(name = "seen", run = ["seen", q.rows[0].state])
`)

	first := h.engine(t)
	_, err := first.RunFile(testItem, testProject, file, modeOff())
	require.Error(t, err)
	require.NoError(t, first.Shutdown(t.Context()))
	require.Positive(t, stripRecords(t, h, `,"held_by":"bob"`), "the record holds the field")

	h.commands.reply = nil

	_, err = resumeAndJoin(t, h.engine(t), h.client(t, testVersion))
	require.NoError(t, err)

	ran := h.commands.ranBy(testItem)
	assert.Equal(t, "seen ready", ran[len(ran)-1], "the replay read the record, not the tracker: %s", strings.Join(ran, "; "))
}

// The control: the queue is the one judge. An item that gets a holder after the queue read starts.
func TestQueue_AnItemAssignedAfterTheQueueReadStarts(t *testing.T) {
	t.Parallel()

	h, q := queueHarness(t, []model.Item{queueItem("21", model.SeverityP1)})
	q.afterFirstRead = func(q *fakeQueue) {
		q.mu.Lock()
		defer q.mu.Unlock()

		q.items[0] = assignedItem("21", "bob", "bob")
	}

	file := queueLoad + `def work(item):
    command(name = "w", run = ["w"])

def main(item):
    q = queue(name = "q")
    gather(spawn(items = [q.rows[0].item], entry = "work", name = "s"), name = "g")
`

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, file), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"w"}, h.commands.ranBy("21"))
}
