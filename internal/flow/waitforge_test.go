package flow

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// viaFlow is a file whose wait asks Ana and bo on item 7. The run fails when the condition wrong holds on the result of the wait.
func viaFlow(wrong string) string {
	return "def main(item):\n" +
		"    r = wait(name = \"ask\", question = \"Ship it?\", to = [\"Ana\", \"bo\"], via = 7, choices = [\"yes\", \"no\"], quorum = 1, timeout = \"1h\")\n" +
		"    if r.timed_out:\n        fail(\"TIMED OUT\")\n" +
		"    if " + wrong + ":\n        fail(\"WRONG \" + str(r.answers) + str(r.verified))\n"
}

// viaOpened starts the file and returns when the wait has recorded its mark and shows who it asks.
func viaOpened(t *testing.T, h *harness, text string) (*Client, <-chan runOutcome) {
	t.Helper()

	h.flowIs(t, text)

	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the run to show who it asks", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		return struct{}{}, askedOf(t, client) != nil, nil
	}})

	return client, done
}

// afterReads returns when the forge has had n more reads of the comments, and the run is still open.
func afterReads(t *testing.T, h *harness, n int) {
	t.Helper()

	want := h.forge.talkRead() + n

	waitOn(t, condition(func() bool { return h.forge.talkRead() >= want }))
}

// stillOpen fails the test when the run has ended.
func stillOpen(t *testing.T, done <-chan runOutcome) {
	t.Helper()

	select {
	case outcome := <-done:
		t.Fatalf("the wait ended with %v, and it must stay open", outcome.err)
	default:
	}
}

func TestWaitForge_CountsACommentOfAListedLogin(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "yes"}`))

	h.forge.say(7, "bo", "yes")

	require.NoError(t, receive(t, done).err)
}

func TestWaitForge_IgnoresACommentOfAnUnlistedLogin(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "yes"}`))

	h.forge.say(7, "mallory", "yes")
	afterReads(t, h, 2)
	stillOpen(t, done)
	assert.Empty(t, askedOf(t, client).Heard)

	h.forge.say(7, "bo", "yes")

	require.NoError(t, receive(t, done).err, "the answer of bo alone counts")
}

func TestWaitForge_IgnoresTheRunnerLogin(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "yes"}`))

	h.forge.say(7, testRunner, "yes")
	afterReads(t, h, 2)
	stillOpen(t, done)
	assert.Empty(t, askedOf(t, client).Heard)

	h.forge.say(7, "bo", "yes")

	require.NoError(t, receive(t, done).err)
}

func TestWaitForge_IgnoresACommentAtOrBelowTheOpenMark(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.forge.say(7, "ana", "yes")

	client, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "no"}`))

	afterReads(t, h, 2)
	stillOpen(t, done)
	assert.Empty(t, askedOf(t, client).Heard, "a comment that was there when the wait opened never counts")

	h.forge.say(7, "bo", "no")

	require.NoError(t, receive(t, done).err)
}

func TestWaitForge_IgnoresAnInboxVoice(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	h.flowIs(t, viaFlow(`r.answers != {"bo": "yes"}`))

	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the run to show who it asks", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		return struct{}{}, askedOf(t, client) != nil, nil
	}})

	asked := askedOf(t, client)

	require.NoError(t, sendAnswerEnvelope(t.Context(), engine.inbox, testRun, voice{Wait: asked.Wait, From: "Ana", Text: "yes"}), "the voice is on the inbox of the run")
	afterReads(t, h, 2)
	stillOpen(t, done)
	assert.Empty(t, askedOf(t, client).Heard)

	h.forge.say(7, "bo", "yes")

	require.NoError(t, receive(t, done).err, "only the comment counts")
}

func TestWaitForge_RecordsTheLoginAndTheComment(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, done := viaOpened(t, h, viaFlow(`r.answers != {"Ana": "yes"} or r.verified != {"Ana": {"login": "ANA", "comment": 1, "via": 7}}`))

	h.forge.say(7, "ANA", "yes")

	require.NoError(t, receive(t, done).err)
}

func TestWaitForge_RedactsTheTextOfACountedComment(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	withRunSecrets(h)

	h.flowIs(t, "def main(item):\n    r = wait(name = \"ask\", question = \"go?\", to = [\"bo\"], via = 7, timeout = \"1h\")\n    if r.answers[\"bo\"] != \"use [redacted]\":\n        fail(\"WRONG \" + str(r.answers))\n")

	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the run to show who it asks", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		return struct{}{}, askedOf(t, client) != nil, nil
	}})

	h.forge.say(7, "bo", "use "+plantedForge)

	require.NoError(t, receive(t, done).err)
}

func TestWaitForge_ReadFailureLeavesTheWaitOpen(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "yes"}`))

	h.forge.failTalk(errFake)
	h.forge.say(7, "bo", "yes")
	afterReads(t, h, 2)
	stillOpen(t, done)
	assert.Empty(t, askedOf(t, client).Heard, "a read that fails counts nothing")

	h.forge.failTalk(nil)

	require.NoError(t, receive(t, done).err, "the next read counts the comment")
}

func TestWaitForge_PollsOnTheScheduleOfTheDesign(t *testing.T) {
	t.Parallel()

	assert.Equal(t, time.Minute, commentsFirst)
	assert.Equal(t, 15*time.Minute, commentsCap)

	h := newHarness(t)
	h.flowIs(t, viaFlow(`r.answers != {"bo": "yes"}`))

	engine := launchedWith(t, h, func(d *Deps) {
		d.Clock.CommentsFirst, d.Clock.CommentsCap = 20*time.Millisecond, 60*time.Millisecond
	})
	done := runInBackground(engine, testItem)

	waitOn(t, condition(func() bool { return h.forge.talkRead() >= 7 }))
	h.forge.say(7, "bo", "yes")
	require.NoError(t, receive(t, done).err)

	h.forge.mu.Lock()
	at := append([]time.Time(nil), h.forge.talkAt...)
	h.forge.mu.Unlock()

	gaps := make([]time.Duration, 0, len(at))
	for i := 1; i < len(at); i++ {
		gaps = append(gaps, at[i].Sub(at[i-1]))
	}

	require.GreaterOrEqual(t, len(gaps), 6)
	assert.GreaterOrEqual(t, gaps[0], 20*time.Millisecond, "the first read waits the first gap")
	assert.GreaterOrEqual(t, gaps[1], 40*time.Millisecond, "the gap doubles")
	assert.GreaterOrEqual(t, gaps[2], 60*time.Millisecond, "the gap reaches the cap")
}

// The schedule is a sum of gaps, so the test counts reads on the gaps and reads no clock: the run sleeps each gap on a durable sleep, and a sleep never ends early.
func TestWaitForge_ReadsSevenTimesInTheFirstHourAndFourAnHourAfter(t *testing.T) {
	t.Parallel()

	e := &Engine{}

	var (
		at    time.Duration
		reads []time.Duration
	)

	for gap := e.firstGap(); at+gap <= 7*24*time.Hour; gap = e.nextGap(gap) {
		at += gap
		reads = append(reads, at)
	}

	within := func(from, to time.Duration) int {
		return len(slices.DeleteFunc(slices.Clone(reads), func(r time.Duration) bool { return r <= from || r > to }))
	}

	assert.Equal(t, []time.Duration{time.Minute, 3 * time.Minute, 7 * time.Minute, 15 * time.Minute, 30 * time.Minute, 45 * time.Minute, 60 * time.Minute}, reads[:7])
	assert.Equal(t, 7, within(0, time.Hour), "seven reads in the first hour")
	assert.Equal(t, 4, within(time.Hour, 2*time.Hour), "four reads an hour after")
	assert.Equal(t, 4, within(10*time.Hour, 11*time.Hour))
	assert.Len(t, reads, 675, "reads in seven days")
}

func TestWaitForge_TheGapDoublesUpToTheCapOfTheClock(t *testing.T) {
	t.Parallel()

	e := &Engine{}
	e.deps.Clock.CommentsFirst, e.deps.Clock.CommentsCap = 20*time.Millisecond, 60*time.Millisecond

	assert.Equal(t, 20*time.Millisecond, e.firstGap())
	assert.Equal(t, 40*time.Millisecond, e.nextGap(20*time.Millisecond))
	assert.Equal(t, 60*time.Millisecond, e.nextGap(40*time.Millisecond))
	assert.Equal(t, 60*time.Millisecond, e.nextGap(60*time.Millisecond))
}

func TestWaitForge_StatusShowsTheDeadlineAndNotThePollWake(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "yes"}`))

	waitOn(t, ownerAsksWithADeadline(t, client))

	first := runInfoOf(t, client).Deadline

	assert.WithinDuration(t, time.Now().Add(time.Hour), first, 5*time.Minute, "the deadline is the end of the timeout")

	afterReads(t, h, 3)

	assert.Equal(t, first, runInfoOf(t, client).Deadline, "the sleep of a read moves with each read, and the deadline does not")

	h.forge.say(7, "bo", "yes")
	require.NoError(t, receive(t, done).err)
}

// runInfoOf is the one open run that the client lists.
func runInfoOf(t *testing.T, client *Client) RunInfo {
	t.Helper()

	infos, err := client.Status()
	require.NoError(t, err)
	require.Len(t, infos, 1)

	return infos[0]
}

func TestWaitForge_RefusesAToThatNamesTheRunnerLogin(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.forge.runner = "ANA"
	h.flowIs(t, viaFlow(`False`))

	outcome := receive(t, runInBackground(h.engine(t), testItem))

	require.ErrorContains(t, outcome.err, "the login that beehest posts as")
	assert.ErrorContains(t, outcome.err, `"Ana"`)
}

func TestWaitForge_RefusesAProjectWithNoForge(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.noForge = true
	h.flowIs(t, viaFlow(`False`))

	outcome := receive(t, runInBackground(h.engine(t), testItem))

	require.ErrorContains(t, outcome.err, "this project has no forge")
}

func TestWaitForge_TrimsTheTextOfAComment(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "yes"}`))

	h.forge.say(7, "bo", "  yes \n")

	require.NoError(t, receive(t, done).err)
}

func TestWaitForge_MatchesALoginWithNoRegardForCase(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	_, done := viaOpened(t, h, viaFlow(`r.answers != {"Ana": "yes"}`))

	h.forge.say(7, "aNa", "yes")

	require.NoError(t, receive(t, done).err, "the answer is recorded under the name that `to` lists")
}
