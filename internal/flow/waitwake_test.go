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

	wake := newWakeups()

	// The fact comes before the first guard read at runCheckEvery, so only the broadcast can end the wait in time.
	time.AfterFunc(runCheckEvery/10, func() {
		fact.set.Store(true)
		wake.fire()
	})

	began := time.Now()
	waitOn(t, fact.waiting(wake))

	assert.Less(t, time.Since(began), runCheckEvery*9/10, "the wait ended on the broadcast, not on a guard read")
	assert.LessOrEqual(t, fact.reads.Load(), int32(2), "one read at the start and one after the firing")
}

func TestWaitOn_AFactThatTheFakeRecordedBeforeTheWaitIsFoundAtOnce(t *testing.T) {
	t.Parallel()

	var fact countedFact

	fact.set.Store(true)

	began := time.Now()
	waitOn(t, fact.waiting(newWakeups()))

	assert.Less(t, time.Since(began), runCheckEvery/2, "the first read of the wait found the fact")
	assert.Equal(t, int32(1), fact.reads.Load())
}

func TestWaitOn_AMissedWakeIsFoundByTheGuardRead(t *testing.T) {
	t.Parallel()

	var fact countedFact

	// The fact is set and nothing fires, so only the guard read can find it.
	time.AfterFunc(runCheckEvery/10, func() { fact.set.Store(true) })

	began := time.Now()
	waitOn(t, fact.waiting(newWakeups()))

	took := time.Since(began)
	assert.GreaterOrEqual(t, took, runCheckEvery/2, "no firing woke the wait before its guard read")
	assert.Less(t, took, runCheckEvery*3/2, "the guard read found the fact")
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

func TestAnswering_ANewAnnounceMarksANewQuestionWhileTheAnsweredOneStillShows(t *testing.T) {
	t.Parallel()

	answered := &answering{open: true, announced: 3}

	assert.False(t, answered.takes(3), "the question that the rig answered shows again with the same announce count")
	assert.True(t, answered.takes(4), "a later announce is a new question")
}

// shownQuestion is an owner client whose status shows one question, and that counts the replies.
type shownQuestion struct {
	replies []Reply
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
	return []dbos.StepInfo{{StepName: sleepStep}}, nil
}

func TestAnswerOnce_ALaterAnnounceMakesTheQuestionThatStillShowsANewOne(t *testing.T) {
	t.Parallel()

	rig := &roundRig{batchRig: &batchRig{h: &harness{wake: newWakeups()}}}
	client := &shownQuestion{}
	owner := &answering{}

	rig.h.wake.fire()
	rig.answerOnce(t, client, owner)
	require.Equal(t, 1, owner.given, "the first read answers the question")

	rig.h.wake.fire()
	rig.answerOnce(t, client, owner)

	assert.Equal(t, 2, owner.given, "a later announce makes the same text a new question")
	assert.Len(t, client.replies, 2)
}

func TestAnswerOnce_TheQuestionThatStillShowsIsNotAnsweredAgainWithoutAnAnnounce(t *testing.T) {
	t.Parallel()

	rig := &roundRig{batchRig: &batchRig{h: &harness{wake: newWakeups()}}}
	client := &shownQuestion{}
	owner := &answering{}

	rig.h.wake.fire()
	rig.answerOnce(t, client, owner)
	rig.answerOnce(t, client, owner)

	assert.Equal(t, 1, owner.given, "no announce came, so the answered question is not a new one")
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
	return []dbos.StepInfo{{StepName: sleepStep}}, nil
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
		case <-time.After(5 * time.Second):
			answered <- false
		}
	}()

	waitOn(t, waiting[struct{}]{what: "the end of the owner steps", ch: finished, wake: rig.h.wake, settling: owner.due, read: func() (struct{}, bool, error) {
		rig.answerOnce(t, client, owner)

		return struct{}{}, false, nil
	}})

	assert.True(t, <-answered, "the owner answers a question that showed after the announce, with no announce again")
}

// recordWithAnnounce is an owner client that shows one question and fires the announce of its wait when the record of the receive is read, as the engine does before it records the receive.
type recordWithAnnounce struct {
	shownQuestion
	wake *wakeups
}

func (c *recordWithAnnounce) records(id string) ([]dbos.StepInfo, error) {
	c.wake.fire()

	return c.shownQuestion.records(id)
}

func TestAnswerOnce_AnAnnounceBetweenTheCountAndTheRecordBelongsToTheQuestionThatIsAnswered(t *testing.T) {
	t.Parallel()

	rig := &roundRig{batchRig: &batchRig{h: &harness{wake: newWakeups()}}}
	client := &recordWithAnnounce{wake: rig.h.wake}
	owner := &answering{}

	rig.answerOnce(t, client, owner)
	require.Equal(t, 1, owner.given)

	rig.answerOnce(t, client, owner)

	assert.Equal(t, 1, owner.given, "the announce that came while the rig answered is the one of the question that it answered, not a new question")
}
