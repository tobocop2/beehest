package flow

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countedFact is a fact that a test sets, and the number of reads that a wait made of it.
type countedFact struct {
	set   atomic.Bool
	reads atomic.Int32
}

func (f *countedFact) waiting(wake *wakeups) waiting[struct{}] {
	return waiting[struct{}]{what: "a counted fact", wake: wake, read: func() (struct{}, bool, error) {
		f.reads.Add(1)

		return struct{}{}, f.set.Load(), nil
	}}
}

func TestWaitOn_AFakeFactWakesTheWaitOnTheBroadcastOfTheHarness(t *testing.T) {
	t.Parallel()

	var fact countedFact

	var ticks atomic.Int32

	wake := newWakeups()

	// The first read sets the fact and fires the broadcast in the goroutine of the wait, so the firing comes before the select and only the broadcast can cause the second read.
	// The guard tick asks settling before it reads, so a tick that ends the wait shows in ticks.
	waits := waiting[struct{}]{what: "a counted fact", wake: wake, settling: func() bool { ticks.Add(1); return true }, read: func() (struct{}, bool, error) {
		if fact.reads.Add(1) == 1 {
			fact.set.Store(true)
			wake.fire()

			return struct{}{}, false, nil
		}

		return struct{}{}, fact.set.Load(), nil
	}}

	waitOn(t, waits)

	assert.Zero(t, ticks.Load(), "the wait ended on the broadcast, not on a guard read")
	assert.Equal(t, int32(2), fact.reads.Load(), "one read at the start and one after the firing")
}

func TestWaitOn_AFactThatTheFakeRecordedBeforeTheWaitIsFoundAtOnce(t *testing.T) {
	t.Parallel()

	var fact countedFact

	fact.set.Store(true)

	var ticks atomic.Int32

	waits := fact.waiting(newWakeups())
	waits.settling = func() bool { ticks.Add(1); return true }

	waitOn(t, waits)

	assert.Zero(t, ticks.Load(), "the first read of the wait found the fact, so no guard tick was asked")
	assert.Equal(t, int32(1), fact.reads.Load())
}

func TestWaitOn_AMissedWakeIsFoundByTheGuardRead(t *testing.T) {
	t.Parallel()

	var reads atomic.Int32

	// The fact shows from the second read and nothing fires, so only a guard read can find it.
	waitOn(t, waiting[struct{}]{what: "a fact that no firing announces", wake: newWakeups(), read: func() (struct{}, bool, error) {
		return struct{}{}, reads.Add(1) > 1, nil
	}})

	assert.Equal(t, int32(2), reads.Load(), "the start read missed the fact and the guard read found it")
}

func TestWaitOn_ReadsOnlyOnTheGuardWhenNothingFires(t *testing.T) {
	t.Parallel()

	var fact countedFact

	time.AfterFunc(runCheckEvery*7/2, func() { fact.set.Store(true) })

	waitOn(t, fact.waiting(nil))

	// The base ticked every 5 ms and read about 70 times in this span. The start read and four guard reads are at most 5.
	assert.LessOrEqual(t, fact.reads.Load(), int32(5))
}

func TestWakeups_AFiringAfterTheTakeWakesTheWaiterThatTookIt(t *testing.T) {
	t.Parallel()

	wake := newWakeups()
	taken := wake.next()

	wake.fire()

	select {
	case <-taken:
	default:
		t.Fatal("a firing after next did not close the channel that next returned")
	}

	select {
	case <-wake.next():
		t.Fatal("a firing closed the channel of the next wait")
	default:
	}
}

func TestWakeups_ANilBroadcastNeverFiresAndNeverWakes(t *testing.T) {
	t.Parallel()

	var wake *wakeups

	wake.fire()

	assert.Nil(t, wake.next())
}

func TestWaitOn_ASettlingWaitReadsOnTheGuardOnlyWhileTheFactIsOnItsWay(t *testing.T) {
	t.Parallel()

	var fact countedFact

	var due atomic.Bool

	wait := fact.waiting(newWakeups())
	wait.settling = due.Load

	// The fact is set at 350 ms with no firing. Nothing is due for the first 250 ms, so only the guard reads after that can find it.
	time.AfterFunc(runCheckEvery*5/2, func() { due.Store(true) })
	time.AfterFunc(runCheckEvery*7/2, func() { fact.set.Store(true) })

	waitOn(t, wait)

	// One read at the start, then the guard reads at 300 ms and 400 ms. A wait that is not settling would read at 100 ms, 200 ms, 300 ms and 400 ms too.
	assert.LessOrEqual(t, fact.reads.Load(), int32(3))
}

func TestWakeups_EachFiringIsCounted(t *testing.T) {
	t.Parallel()

	wake := newWakeups()

	wake.fire()
	wake.fire()

	assert.Equal(t, 2, wake.count())

	var none *wakeups

	assert.Equal(t, 0, none.count())
}

func TestFakeCommands_TheNotifyOfTheRigFiresTheWakeAndIsNotRecorded(t *testing.T) {
	t.Parallel()

	wake := newWakeups()
	commands := &fakeCommands{wake: wake}
	taken := wake.next()

	_, err := commands.Run(t.Context(), CommandRequest{Run: []string{rigNotifyProgram, testItem, "a question"}})
	require.NoError(t, err)

	select {
	case <-taken:
	default:
		t.Fatal("the notify of the rig did not fire the wake")
	}

	_, err = commands.Run(t.Context(), CommandRequest{Run: []string{"other", testItem}})
	require.NoError(t, err)

	assert.Equal(t, []string{"other " + testItem}, commands.ran(), "the notify of the rig is not a request that a test sees")
	assert.Equal(t, 1, wake.count(), "a command that is not the notify of the rig fires nothing")
}

func TestAnswering_ANewReceiveRecordMarksANewQuestionWhileTheAnsweredOneStillShows(t *testing.T) {
	t.Parallel()

	answered := &answering{open: true, receive: 3}

	assert.False(t, answered.takes(3), "the question that the rig answered shows again with the same record of its receive")
	assert.True(t, answered.takes(4), "a record of a later receive is a new question")
}

// shownQuestion is an owner client whose status shows one question, and that counts the replies. receive is the step number of the record of the receive.
type shownQuestion struct {
	replies []Reply
	receive int
}

func (c *shownQuestion) Status() ([]RunInfo, error) {
	return []RunInfo{{ID: "run-1", Question: "ship it?"}}, nil
}

func (c *shownQuestion) Steps(string) (RunSteps, error) { return RunSteps{}, nil }

func (c *shownQuestion) Reply(_ string, reply Reply) error {
	c.replies = append(c.replies, reply)

	return nil
}

func (c *shownQuestion) records(string) ([]dbos.StepInfo, error) {
	return []dbos.StepInfo{{StepName: deadlineStep, StepID: c.receive}}, nil
}

func TestAnswerOnce_ARecordOfALaterReceiveMakesTheQuestionThatStillShowsANewOne(t *testing.T) {
	t.Parallel()

	rig := &roundRig{batchRig: &batchRig{h: &harness{wake: newWakeups()}}}
	client := &shownQuestion{receive: 4}
	owner := &answering{}

	rig.answerOnce(t, client, owner)
	require.Equal(t, 1, owner.given, "the first read answers the question")

	client.receive = 7
	rig.answerOnce(t, client, owner)

	assert.Equal(t, 2, owner.given, "the record of a later receive makes the same text a new question")
	assert.Len(t, client.replies, 2)
}

func TestAnswerOnce_AStrayAnnounceAfterTheAnswerAndBeforeTheClearGivesNoSecondAnswer(t *testing.T) {
	t.Parallel()

	rig := &roundRig{batchRig: &batchRig{h: &harness{wake: newWakeups()}}}
	client := &shownQuestion{receive: 4}
	owner := &answering{}

	rig.answerOnce(t, client, owner)
	require.Equal(t, 1, owner.given, "the first read answers the question")

	// A merge wait, a notice of a failed draft or the announce of another run fires the wake while the question still shows.
	rig.h.wake.fire()
	rig.h.wake.fire()
	rig.answerOnce(t, client, owner)

	assert.Equal(t, 1, owner.given, "the question has the same record of its receive, so the announces make it no new question")
	assert.Len(t, client.replies, 1)
}

// lateQuestion is an owner client whose status shows no question until the test shows it. It reports each status read on reads and each reply on answered.
type lateQuestion struct {
	shown    atomic.Bool
	reads    chan struct{}
	answered chan struct{}
	once     sync.Once
}

func (c *lateQuestion) Status() ([]RunInfo, error) {
	c.reads <- struct{}{}

	if !c.shown.Load() {
		return nil, nil
	}

	return []RunInfo{{ID: "run-1", Question: "ship it?"}}, nil
}

func (c *lateQuestion) Steps(string) (RunSteps, error) { return RunSteps{}, nil }

func (c *lateQuestion) Reply(string, Reply) error {
	c.once.Do(func() { close(c.answered) })

	return nil
}

func (c *lateQuestion) records(string) ([]dbos.StepInfo, error) {
	return []dbos.StepInfo{{StepName: deadlineStep}}, nil
}

func TestWaitOn_TheOwnerAnswersAQuestionThatShowsAfterTheAnnounceThatFoundNone(t *testing.T) {
	t.Parallel()

	rig := &roundRig{batchRig: &batchRig{h: &harness{wake: newWakeups()}}}
	client := &lateQuestion{reads: make(chan struct{}, 64), answered: make(chan struct{})}
	owner := &answering{}
	finished := make(chan struct{})
	answered := make(chan bool, 1)

	// The steps of the owner run beside the wait, and they use no assertion: the wait of the test goroutine ends when they finish.
	go func() {
		defer close(finished)

		<-client.reads // the read at the start of the wait finds no question
		rig.h.wake.fire()
		<-client.reads // the read after the announce finds none either
		client.shown.Store(true)

		select {
		case <-client.answered:
			answered <- true
		case <-time.After(soonBound):
			answered <- false
		}
	}()

	waitOn(t, waiting[struct{}]{what: "the end of the owner steps", ch: finished, wake: rig.h.wake, settling: owner.due, read: func() (struct{}, bool, error) {
		rig.answerOnce(t, client, owner)

		return struct{}{}, false, nil
	}})

	assert.True(t, <-answered, "the owner answers a question that showed after the announce, with no announce again")
}

func TestChainWait_TheGuardOfARoundCountsTheStepsOfEveryRunOfTheStore(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.flowIs(t, "def main(item):\n    now()\n")
	engine := h.engine(t)
	client := h.client(t, testVersion)
	rig := &roundRig{batchRig: &batchRig{h: h}}
	chain := rig.chainWait(t, client, &answering{}, "main")

	want := 0

	for _, item := range []string{"21", "22"} {
		_, err := engine.Run(item, testProject)
		require.NoError(t, err)

		run := "item-" + item + "-r1"
		steps, err := dbos.GetWorkflowSteps(engine.ctx, run)
		require.NoError(t, err)
		require.NotEmpty(t, steps)

		want += len(steps)

		handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, run)
		require.NoError(t, err)

		for name, count := range map[string]func() (int, error){"the chain": chain.steps, "the pass": passWait(engine.ctx, handle).steps} {
			require.NotNil(t, count, name)

			got, err := count()
			require.NoError(t, err)
			assert.Equal(t, want, got, "%s counts the steps of each run", name)
		}
	}
}

func TestChainWait_TheGuardReadsEveryTickOnlyWhileAnAnswerIsDue(t *testing.T) {
	t.Parallel()

	wake := newWakeups()
	rig := &roundRig{batchRig: &batchRig{h: &harness{wake: wake}}}
	owner := &answering{}

	wait := rig.chainWait(t, nil, owner, "main")

	require.NotNil(t, wait.settling, "the wait for the end of the chain settles on the owner loop")
	assert.Same(t, wake, wait.wake, "the wait reads after each announce of the harness")
	assert.False(t, wait.settling(), "no answer is due, so the guard reads once every stallEvery")

	owner.pending = true

	assert.True(t, wait.settling(), "an answer is due, so the guard reads on every tick")
}
