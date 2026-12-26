package flow

import (
	"context"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/step"
)

// viaPlan is a wait that names ana and item 7.
func viaPlan(from []string, via int) waitPlan {
	return waitPlan{asked: Asked{From: from}, via: via}
}

func TestWaitForge_RouteOfChoosesTheForgeForAPatchedRunAndTheInboxForAnOlderOne(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		plan    waitPlan
		patched bool
		forged  bool
		err     string
	}{
		"patched pair":             {plan: viaPlan([]string{"ana"}, 7), patched: true, forged: true},
		"patched to only":          {plan: viaPlan([]string{"ana"}, 0), patched: true, err: "to needs `via`"},
		"patched via only":         {plan: viaPlan(nil, 7), patched: true, err: "via needs `to`"},
		"older run with via":       {plan: viaPlan([]string{"ana"}, 7), err: "recorded its wait before `via` was a keyword, so it cannot read comments. the next step"},
		"older run with to only":   {plan: viaPlan([]string{"ana"}, 0)},
		"older run with no people": {plan: viaPlan(nil, 0)},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			forged, err := routeOf(tc.plan, tc.patched, "the next step")

			assert.Equal(t, tc.forged, forged)

			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, tc.err)
		})
	}
}

func TestWaitForge_ATallyKeepsTheNewestCommentOfAName(t *testing.T) {
	t.Parallel()

	asked := &Asked{From: []string{"ana"}}
	count := newTally()

	assert.True(t, count.takeForge(asked, forgeVoice{Name: "ana", Login: "ana", Comment: 3, Text: "yes"}, 7))
	assert.Equal(t, forgeProof{Login: "ana", Comment: 3, Via: 7}, count.verified["ana"])
	assert.False(t, count.takeForge(asked, forgeVoice{Name: "ana", Login: "ana", Comment: 3, Text: "no"}, 7), "the same comment counts once")
	assert.False(t, count.takeForge(asked, forgeVoice{Name: "ana", Login: "ana", Comment: 2, Text: "no"}, 7), "an older comment never replaces a counted one")
	assert.Equal(t, "yes", count.answers["ana"])

	assert.True(t, count.takeForge(asked, forgeVoice{Name: "ana", Login: "ANA", Comment: 5, Text: "no"}, 7), "a newer comment replaces it")
	assert.Equal(t, forgeProof{Login: "ANA", Comment: 5, Via: 7}, count.verified["ana"])
	assert.Equal(t, "no", count.answers["ana"])
}

func TestWaitForge_TheNewestCommentOfALoginWinsInOneRead(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	asked := Asked{From: []string{"Ana"}, Choices: []string{"yes", "no"}}

	rows := talkOf(
		commentOf(2, "ana", "no"),
		commentOf(9, "ANA", "yes"),
		commentOf(4, "ana", "maybe"),
		commentOf(1, "ana", "yes"),
	)

	got := engine.voicesOf(rows, asked, 1)

	assert.Equal(t, []forgeVoice{{Name: "Ana", Login: "ANA", Comment: 9, Text: "yes"}}, got)
}

func TestWaitForge_AFailedReadOfTheMarkOrOfTheLoginFailsTheOpen(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := launchedWith(t, h, func(d *Deps) { d.Forge = loginFails{h.forge} })

	_, err := engine.readMark(t.Context(), testProject, 7)
	require.ErrorContains(t, err, "read the login that beehest posts as")

	h.forge.failTalk(errFake)

	_, err = engine.readMark(t.Context(), testProject, 7)
	require.ErrorContains(t, err, "read the comments of #7")

	engine.deps.Forge = nil

	_, err = engine.readMark(t.Context(), testProject, 7)
	require.ErrorIs(t, err, errWaitNoForge)
}

// loginFails is the fake forge with a login that cannot be read.
type loginFails struct{ *fakeForge }

func (loginFails) Login(context.Context, string) (string, error) { return "", errFake }

func TestWaitForge_TheMarkIsTheNewestCommentAndTheRunnerLogin(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := idleEngine(t, h)

	empty, err := engine.readMark(t.Context(), testProject, 7)
	require.NoError(t, err)
	assert.Equal(t, forgeMark{Runner: testRunner}, empty)

	h.forge.say(7, "ana", "one")
	h.forge.say(7, "bo", "two")
	h.forge.say(8, "bo", "elsewhere")

	got, err := engine.readMark(t.Context(), testProject, 7)
	require.NoError(t, err)
	assert.Equal(t, forgeMark{Comment: 2, Runner: testRunner}, got)
}

func TestWaitForge_APollThatFailsRewindsToTheDeadlineOfAWaitThatCountedNothing(t *testing.T) {
	t.Parallel()

	failed := dbos.StepInfo{StepID: 11, StepName: waitPollStep, Error: errFake}

	opening := []dbos.StepInfo{
		{StepID: 4, StepName: setEventStep},
		{StepID: 5, StepName: deadlineStep},
		{StepID: 6, StepName: setEventStep},
		{StepID: 7, StepName: sleepStep},
		{StepID: 8, StepName: waitPollStep},
		{StepID: 9, StepName: sleepStep},
		{StepID: 10, StepName: waitPollStep},
		{StepID: 11, StepName: sleepStep},
		failed,
	}
	assert.Equal(t, 5, rewindPoint(opening, failed), "the deadline is recorded again, and the event that follows it is shown again")

	bare := []dbos.StepInfo{
		{StepID: 5, StepName: deadlineStep},
		{StepID: 6, StepName: sleepStep},
		failed,
	}
	assert.Equal(t, 5, rewindPoint(bare, failed), "a wait with no event after its deadline rewinds to the deadline")

	counted := []dbos.StepInfo{
		{StepID: 5, StepName: deadlineStep},
		{StepID: 6, StepName: setEventStep},
		{StepID: 7, StepName: sleepStep},
		{StepID: 8, StepName: waitPollStep},
		{StepID: 9, StepName: setEventStep},
		{StepID: 10, StepName: sleepStep},
		failed,
	}
	assert.Equal(t, 11, rewindPoint(counted, failed), "an event after a read shows a counted comment, so the read keeps its own step")

	alone := []dbos.StepInfo{{StepID: 3, StepName: "command#1"}, failed}
	assert.Equal(t, 11, rewindPoint(alone, failed), "a read with no deadline before it keeps its own step")
}

func TestWaitForge_AnAnswerThatTheInboxCarriesIsRefusedForAWaitWithVia(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "yes"}`))

	err := client.Reply(testItem, Reply{From: "bo", Text: "yes"})
	require.ErrorContains(t, err, "takes answers as comments on #7 by: Ana, bo")

	assert.Empty(t, askedOf(t, client).Heard)

	h.forge.say(7, "bo", "yes")
	require.NoError(t, receive(t, done).err)
}

func TestWaitForge_TheAskEventIsClearedWhenTheWaitEnds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	engine := h.engine(t)
	h.flowIs(t, viaFlow(`r.answers != {"bo": "yes"}`))

	client := h.client(t, testVersion)
	done := runInBackground(engine, testItem)

	waitOn(t, waiting[struct{}]{what: "the run to show who it asks", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		return struct{}{}, askedOf(t, client) != nil, nil
	}})

	h.forge.say(7, "bo", "yes")
	require.NoError(t, receive(t, done).err)

	asked, err := dbos.GetEvent[Asked](engine.ctx, testRun, askKey, 0)
	require.NoError(t, err)
	assert.Equal(t, Asked{}, asked, "an ended wait shows nobody that it asks")
}

func TestWaitForge_TheEventShowsTheEndOfTheDeadlineAndTheViaItem(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client, done := viaOpened(t, h, viaFlow(`r.answers != {"bo": "yes"}`))

	waitOn(t, waiting[struct{}]{what: "the event to hold the end of the wait", read: func() (struct{}, bool, error) {
		asked := askedOf(t, client)

		return struct{}{}, asked != nil && !asked.End.IsZero(), nil
	}})

	asked := askedOf(t, client)

	assert.Equal(t, 7, asked.Via)
	assert.WithinDuration(t, time.Now().Add(time.Hour), asked.End, 5*time.Minute)

	h.forge.say(7, "bo", "yes")
	require.NoError(t, receive(t, done).err)
}

// oldPeopleFlow is a wait that names bo and sets no `via`. The keyword `to` goes through a dict, so the check of the file does not see it, as a file of an open run of the build before `via`
// recorded it: the check refuses such a file at a new start, but recovery of an open run opens the pinned file and checks nothing.
const oldPeopleFlow = "def main(item):\n    r = wait(name = \"ask\", question = \"Ship it?\", timeout = \"1h\", **{\"to\": [\"bo\"]})\n    if r.answers != {\"bo\": \"yes\"} or r.verified != {}:\n        fail(\"WRONG \" + str(r.answers) + str(r.verified))\n"

// The build with the patch finishes an open wait of the older build on the inbox of the run. A replay that read the forge for it would move the run onto a record that has no mark.
func TestPatch_WaitPeopleReplaysARunRecordedBeforeThePatch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := writeFlow(t, oldPeopleFlow)

	h.oldBuild()
	interrupted(t, h, file)

	h.opts.Modules = []step.Module{StepModule()}

	engine := h.engine(t)
	client := h.client(t, testVersion)
	done := runInBackground2(engine, file)

	waitOn(t, waiting[struct{}]{what: "the open run to take the answer of bo", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		return struct{}{}, client.Reply(testItem, Reply{From: "bo", Text: "yes"}) == nil, nil
	}})

	require.NoError(t, receive(t, done).err, "the run keeps the inbox that it recorded")

	names, err := client.stepNames(testRun)
	require.NoError(t, err)
	assert.Zero(t, namedCount(names, "DBOS.patch-"+waitPeoplePatch), "a run from before the patch records no marker")
	assert.Zero(t, namedCount(names, waitMarkStep), "and reads no comment")
	assert.Zero(t, h.forge.talkRead())
}

func TestPatch_WaitPeopleRefusesAViaOnARunRecordedBeforeThePatch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := writeFlow(t, viaFlow(`False`))

	h.oldBuild()
	interrupted(t, h, file)

	h.opts.Modules = []step.Module{StepModule()}

	outcome := receive(t, runInBackground2(h.engine(t), file))

	require.ErrorContains(t, outcome.err, "recorded its wait before `via` was a keyword")
	assert.Zero(t, h.forge.talkRead(), "the refusal reads no comment")
}

func TestPatch_WaitPeopleReplaysARunRecordedAfterThePatch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := writeFlow(t, viaFlow(`r.answers != {"bo": "yes"}`))

	interrupted(t, h, file)

	first := h.forge.talkRead()
	require.Positive(t, first, "the first run read the mark")

	h.forge.say(7, "bo", "yes")

	engine := h.engine(t)
	client := h.client(t, testVersion)

	require.NoError(t, receive(t, runInBackground2(engine, file)).err, "the replay reads the comment above the recorded mark")

	names, err := client.stepNames(testRun)
	require.NoError(t, err)
	assert.Equal(t, 1, namedCount(names, "DBOS.patch-"+waitPeoplePatch), "one marker")
	assert.Equal(t, 1, namedCount(names, waitMarkStep), "the replay reads the recorded mark and does not take a new one")
	assert.Equal(t, 1, namedCount(names, deadlineStep), "the replay keeps the recorded deadline")
}

func TestWaitForge_TheDryForgeReadsNoCommentAndGivesALogin(t *testing.T) {
	t.Parallel()

	rows, err := dryForge{}.Comments(t.Context(), testProject, 7)
	require.NoError(t, err)
	assert.Empty(t, rows)

	login, err := dryForge{}.Login(t.Context(), testProject)
	require.NoError(t, err)
	assert.Equal(t, dryLogin, login)
}

func TestWaitForge_AnEndedWaitIsPastItsEndAtOrAfterTheMoment(t *testing.T) {
	t.Parallel()

	end := time.UnixMilli(5000)

	assert.False(t, endedAt(time.Time{}, 1<<40), "a wait with no timeout never ends")
	assert.False(t, endedAt(end, 4999))
	assert.True(t, endedAt(end, 5000))
	assert.True(t, endedAt(end, 5001))
}

// commentOf is a conversation comment of a login with an id.
func commentOf(id int64, login, text string) model.Comment {
	return model.Comment{ID: id, User: model.Account{Login: login}, Body: text}
}

// talkOf is the comments of a conversation in the order given.
func talkOf(rows ...model.Comment) []model.Comment { return rows }

func TestWaitForge_AViaThatIsNotTheNumberOfAnItemIsRefusedAtTheCall(t *testing.T) {
	t.Parallel()

	var plan waitPlan

	require.NoError(t, plan.forgeItem(0, false), "a call without via names no item")
	assert.Zero(t, plan.via)
	require.ErrorContains(t, plan.forgeItem(0, true), "via must be the number of a pull request or issue")

	require.NoError(t, plan.forgeItem(7, true))
	assert.Equal(t, 7, plan.via)

	h := newHarness(t)
	h.flowIs(t, "def main(item):\n    wait(name = \"ask\", question = \"q\", to = [\"ana\"], via = 0)\n")

	outcome := receive(t, runInBackground(h.engine(t), testItem))

	require.ErrorContains(t, outcome.err, "via must be the number of a pull request or issue")
}

func TestWaitForge_AFailedReadOfTheCommentsWhenTheWaitOpensFailsTheWait(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.forge.talkErr = errFake
	h.flowIs(t, viaFlow(`False`))

	outcome := receive(t, runInBackground(h.engine(t), testItem))

	require.ErrorContains(t, outcome.err, "cannot open its wait")
	assert.ErrorContains(t, outcome.err, "read the comments of #7", "the wait does not take the failed read for an empty conversation")
}

func TestWaitForge_AFailedReadOfTheLoginWhenTheWaitOpensFailsTheWait(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.forge.loginErr = errFake
	h.flowIs(t, viaFlow(`False`))

	outcome := receive(t, runInBackground(h.engine(t), testItem))

	require.ErrorContains(t, outcome.err, "cannot open its wait")
	assert.ErrorContains(t, outcome.err, "read the login that beehest posts as", "the wait does not take the failed read for a login that no `to` lists")
}
