package flow

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	forgepkg "github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// lateForge is a forge that gives the heads of a script, one for each read, and the last one again after that. waits are the pauses that the engine asked for between two reads.
type lateForge struct {
	mu    sync.Mutex
	heads []string
	reads int
	waits []time.Duration
	// onWait, when set, runs in each pause and gives its error.
	onWait func(ctx context.Context) error
}

func (f *lateForge) next() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	head := f.heads[min(f.reads, len(f.heads)-1)]
	f.reads++

	return head
}

func (f *lateForge) count() (reads, waits int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.reads, len(f.waits)
}

// pause is the clock of the tests: it records the wait and returns at once.
func (f *lateForge) pause(ctx context.Context, d time.Duration) error {
	f.mu.Lock()
	f.waits = append(f.waits, d)
	f.mu.Unlock()

	if f.onWait != nil {
		return f.onWait(ctx)
	}

	return nil
}

// lateWorld is the forge that the real check of a preflight reads: each read of the pull request takes the next head of the script.
type lateWorld struct {
	*shipWorld
	late *lateForge
	t    *testing.T
}

func (w lateWorld) PRView(context.Context, int, ...string) (model.PullRequest, error) {
	return preflightPull(w.t, w.late.next(), nil), nil
}

// review answers a review of want as the forge does: a review at another head is refused.
func (f *lateForge) review(want string) error {
	if head := f.next(); head != want {
		return &forgepkg.HeadMovedError{PR: testPull, Want: want, Head: head}
	}

	return nil
}

// lateReviewForge posts a review through a lateForge.
type lateReviewForge struct {
	*fakeForge
	late *lateForge
}

func (f lateReviewForge) Review(ctx context.Context, project, item string, pr int, req ReviewRequest) (int, error) {
	if err := f.late.review(req.Head); err != nil {
		return 0, err
	}

	return f.fakeForge.Review(ctx, project, item, pr, req)
}

// walkLate runs the body over a forge that gives the heads, with a clock that does not wait.
func walkLate(t *testing.T, h *harness, late *lateForge, body string) (*Engine, error) {
	t.Helper()

	h.preflight = preflightOver{world: lateWorld{shipWorld: &shipWorld{}, late: late, t: t}}
	engine := h.engineWith(t, func(e *Engine) {
		e.deps.Clock.Pause = late.pause
		e.deps.Forge = lateReviewForge{fakeForge: h.forge, late: late}
	})
	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(body)), modeOff())

	return engine, err
}

// pushLine is a push of head over the lease expect.
func pushLine(head, expect string) string {
	return `push(branch = "fix-7", head = "` + head + `", expect = "` + expect + `")
`
}

// readLine reads the pull request at want and reports the verdict.
func readLine(want string) string {
	return `pf = preflight(head = "` + want + `", name = "r")
command(name = "report", run = ["report", pf.stop, str(pf.code), pf.reason])
`
}

func TestLateHead_APreflightAfterAPushWaitsForTheForgeToGiveThePushedHead(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, late := newOn(t), &lateForge{heads: []string{headA, headA, headB}}

			_, err := walkLate(t, h, late, pushLine(headB, headA)+readLine(headB))

			require.NoError(t, err)
			assert.Equal(t, []string{"report UNCHANGED 0 "}, h.commands.ran())
			assert.Equal(t, []time.Duration{lateEvery, lateEvery}, late.waits)
		})
	}
}

func TestLateHead_TheReplacedHeadComesFromTheNewestPushThatChangedTheBranch(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"a push with no lease after another push":    pushLine(headA, "") + pushLine(headB, ""),
		"the same push again with a lease on itself": pushLine(headB, headA) + pushLine(headB, headB),
		"the same push again with no lease":          pushLine(headB, headA) + pushLine(headB, ""),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, late := newHarness(t), &lateForge{heads: []string{headA, headB}}

			_, err := walkLate(t, h, late, body+readLine(headB))

			require.NoError(t, err)
			assert.Equal(t, []string{"report UNCHANGED 0 "}, h.commands.ran())
		})
	}
}

func TestLateHead_AnyOtherHeadStopsAtTheFirstReadThatGivesIt(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		body  string
		heads []string
		found string
		reads int
	}{
		"a head that no push replaced":             {body: pushLine(headB, headA), heads: []string{headC}, found: headC, reads: 1},
		"a head that no push replaced, after late": {body: pushLine(headB, headA), heads: []string{headA, headC}, found: headC, reads: 2},
		"no push of the run":                       {heads: []string{headA}, found: headA, reads: 1},
		"a push of another head":                   {body: pushLine(headC, headA), heads: []string{headA}, found: headA, reads: 1},
		"a first push with no lease":               {body: pushLine(headB, ""), heads: []string{headA}, found: headA, reads: 1},
		"an older push to another branch": {
			body: strings.Replace(pushLine(headA, ""), "fix-7", "other", 1) + pushLine(headB, ""), heads: []string{headA}, found: headA, reads: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, late := newHarness(t), &lateForge{heads: tc.heads}

			_, err := walkLate(t, h, late, tc.body+readLine(headB))

			require.NoError(t, err)
			require.Len(t, h.commands.ran(), 1)
			assert.Contains(t, h.commands.ran()[0], "report HEAD MOVED 5 STOP: the head moved. You expected "+headB+"; the head is now "+tc.found)

			reads, waits := late.count()
			assert.Equal(t, tc.reads, reads)
			assert.Equal(t, tc.reads-1, waits)
		})
	}
}

func TestLateHead_TheWaitEndsWithAStopThatDoesNotSayThatTheHeadMoved(t *testing.T) {
	t.Parallel()

	h, late := newHarness(t), &lateForge{heads: []string{headA}}

	_, err := walkLate(t, h, late, pushLine(headB, headA)+readLine(headB))

	require.NoError(t, err)
	require.Len(t, h.commands.ran(), 1)
	assert.Contains(t, h.commands.ran()[0], "report HEAD LATE 12 STOP: the forge still gives "+headA+", the head from before the push of "+headB)
	assert.NotContains(t, strings.ToLower(h.commands.ran()[0]), "moved")

	reads, waits := late.count()
	assert.Equal(t, lateReads, reads)
	assert.Equal(t, lateReads-1, waits)
}

// canceler returns a function that cancels the run of the test item and waits until the engine has seen it.
func canceler(t *testing.T, h *harness, client *Client) func() error {
	t.Helper()

	return func() error {
		if err := client.Cancel(testItem); err != nil {
			return err
		}

		h.tick(t)

		return nil
	}
}

func TestLateHead_ACancelEndsTheWait(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"preflight": readLine(headB),
		"pr_review": `pr_review(head = "` + headB + `", event = "comment", text = "x", key = "rv", failure = "return", name = "r")
command(name = "report", run = ["report"])
`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, late := newHarness(t), &lateForge{heads: []string{headA}}
			stop := canceler(t, h, h.client(t, testVersion))
			late.onWait = func(ctx context.Context) error {
				if err := stop(); err != nil {
					return err
				}

				<-ctx.Done()

				return context.Cause(ctx)
			}

			_, err := walkLate(t, h, late, pushLine(headB, headA)+body)

			require.Error(t, err)
			assert.Empty(t, h.commands.ran(), "the run went no further")

			reads, waits := late.count()
			assert.Equal(t, 1, reads)
			assert.Equal(t, 1, waits)
		})
	}
}

func TestLateHead_AReviewAfterAPushWaitsAndIsPostedOnce(t *testing.T) {
	t.Parallel()

	h, late := newHarness(t), &lateForge{heads: []string{headA, headB}}

	_, err := walkLate(t, h, late, pushLine(headB, headA)+`pr_review(head = "`+headB+`", event = "comment", text = "x", key = "rv", name = "r")
`)

	require.NoError(t, err)
	assert.Len(t, h.forge.reviewed, 1)
}

func TestLateHead_AReviewThatTheForgeKeepsLatePostsNothingAndDoesNotSayMoved(t *testing.T) {
	t.Parallel()

	h, late := newHarness(t), &lateForge{heads: []string{headA}}

	_, err := walkLate(t, h, late, pushLine(headB, headA)+`pr_review(head = "`+headB+`", event = "comment", text = "x", key = "rv", name = "r")
`)

	require.ErrorContains(t, err, lateText(headB, headA)+". No review was posted")
	require.NotErrorIs(t, err, forgepkg.ErrHeadMoved)
	assert.NotContains(t, err.Error(), "moved")
	assert.Empty(t, h.forge.reviewed)
}

func TestSettledMerge_ALateHeadIsReadAgainAndEndsAsACauseThatCanPass(t *testing.T) {
	t.Parallel()

	moved := func(head string) merge.Result {
		return merge.Result{Stop: merge.Refused, Other: head, Refusal: []string{"REFUSE: head " + head}}
	}

	for name, tc := range map[string]struct {
		heads  []string
		stop   merge.Stop
		reason merge.Reason
		reads  int
		text   string
	}{
		"late, then the pushed head": {heads: []string{headA, headB}, stop: merge.Done, reads: 2},
		"late to the end":            {heads: []string{headA}, stop: merge.Refused, reason: merge.Transient, reads: lateReads, text: "the forge still gives " + headA},
		"another head":               {heads: []string{headC}, stop: merge.Refused, reads: 1, text: "REFUSE: head " + headC},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, late := newHarness(t), &lateForge{heads: tc.heads}
			engine, err := walkLate(t, h, late, pushLine(headB, headA))
			require.NoError(t, err)

			got, err := settledMerge(t.Context(), engine, pushedHead{project: testProject, item: testItem, head: headB}, func(context.Context) (merge.Result, error) {
				if head := late.next(); head != headB {
					return moved(head), nil
				}

				return merge.Result{Stop: merge.Done}, nil
			})

			require.NoError(t, err)
			assert.Equal(t, tc.stop, got.Stop)
			assert.Equal(t, tc.reason, got.Reason)
			assert.Contains(t, strings.Join(got.Refusal, "\n"), tc.text)

			reads, _ := late.count()
			assert.Equal(t, tc.reads, reads)
		})
	}
}

func TestClock_ThePauseOfTheEngineEndsWithTheContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.ErrorIs(t, clock{}.pause(ctx, time.Hour), context.Canceled)
}

func TestLateHead_AReadThatFailsInTheWaitIsTheErrorOfTheStep(t *testing.T) {
	t.Parallel()

	h, late := newHarness(t), &lateForge{heads: []string{headA}}
	engine, err := walkLate(t, h, late, pushLine(headB, headA))
	require.NoError(t, err)

	down := errors.New("the forge is down")
	answers := []error{nil, down}

	_, isLate, err := settledRead(t.Context(), engine, pushedHead{project: testProject, item: testItem, head: headB}, func(context.Context) (headRead[int], error) {
		err := answers[0]
		answers = slices.Delete(answers, 0, 1)

		return headRead[int]{Other: headA}, err
	})

	require.ErrorIs(t, err, down)
	assert.False(t, isLate)
}

func TestLateHead_AResumeAndAForkReplayTheReadAndAskTheForgeNothing(t *testing.T) {
	t.Parallel()

	h, late := newHarness(t), &lateForge{heads: []string{headA, headB, headC}}
	client := h.client(t, testVersion)
	stop := canceler(t, h, client)

	var stops atomic.Int32

	h.commands.before = func(_ context.Context, request CommandRequest) error {
		if !slices.Equal(request.Run, []string{"stop"}) || stops.Add(1) > 1 {
			return nil
		}

		return errors.Join(stop(), errFake)
	}

	engine, err := walkLate(t, h, late, pushLine(headB, headA)+readLine(headB)+`command(name = "stop", run = ["stop"])
command(name = "again", run = ["again", pf.stop])
`)
	require.Error(t, err, "control: the run is canceled after the read")

	reads, _ := late.count()
	require.Equal(t, 2, reads)

	_, err = resumeAndJoin(t, engine, client)
	require.NoError(t, err)

	w := &forkWorld{h: h, engine: engine, client: client}
	id := w.fork(t, testRun, "command:stop#2", nil)

	assert.Equal(t, dbos.WorkflowStatusSuccess, w.row(t, id).Status)
	assert.Equal(t, []string{"again UNCHANGED", "again UNCHANGED"}, linesOf(h.commands.ran(), "again "))

	again, _ := late.count()
	assert.Equal(t, reads, again, "the resume and the fork read the record of the wait and not the forge")
}

// lateHandRig is a hand-off of item 1 whose own run pushed its head over headA. The forge gives the views of the script.
func lateHandRig(t *testing.T, views ...func(*handRig) fakePull) (*handRig, *Engine, *lateForge) {
	t.Helper()

	rig, late := newHandRig(t), &lateForge{}

	script := make([]fakePull, len(views))
	for at, view := range views {
		script[at] = view(rig)
	}

	rig.script("1", script...)

	engine := rig.engine(t)
	engine.deps.Clock.Pause = late.pause

	_, err := engine.RunFile("1", testProject, writeFlow(t, bodyFlow(pushLine(rig.heads["1"], headA))), modeOff())
	require.NoError(t, err)

	return rig, engine, late
}

// viewAt is an open pull request at the pushed head, or at the head given.
func viewAt(draft bool, head ...string) func(*handRig) fakePull {
	return func(r *handRig) fakePull { return r.view("1", "OPEN", draft, head...) }
}

func mergedView(r *handRig) fakePull { return r.view("1", "MERGED", false) }

func TestLateHead_AHandOffWaitsForTheForgeToGiveThePushedHead(t *testing.T) {
	t.Parallel()

	rig, engine, late := lateHandRig(t, viewAt(true, headA), viewAt(true), mergedView)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(rig.stops("1", ""))), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"1:false"}, rig.host.pr.marked())
	assert.Equal(t, []string{"stops 1   "}, linesOf(rig.h.commands.ran(), "stops "))

	_, waits := late.count()
	assert.Equal(t, 1, waits)
}

func TestLateHead_AHandOffThatTheForgeKeepsLateIsDeferredAndADraft(t *testing.T) {
	t.Parallel()

	rig, engine, _ := lateHandRig(t, viewAt(false, headA))

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(rig.stops("1", ""))), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"1:true"}, rig.host.pr.marked(), "a ready pull request at a head that nobody proved goes back to draft")
	assert.Equal(t, []string{"stops   1:" + lateText(rig.heads["1"], headA) + " "}, linesOf(rig.h.commands.ran(), "stops "))
}

func TestLateHead_TheGuardsOfAHandOffThatReadALateHeadDeferTheMember(t *testing.T) {
	t.Parallel()

	rig, engine, late := lateHandRig(t, viewAt(true))
	rig.merger.verdicts["1"] = merge.Result{Stop: merge.Refused, Other: headA, Refusal: []string{"REFUSE: head"}}

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(rig.stops("1", ""))), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"stops   1:REFUSE: " + lateText(rig.heads["1"], headA) + " "}, linesOf(rig.h.commands.ran(), "stops "))

	_, waits := late.count()
	assert.Equal(t, lateReads-1, waits)
}

func TestLateHead_AMergeWaitsForTheForgeToGiveTheGatedHead(t *testing.T) {
	t.Parallel()

	late := merge.Result{Stop: merge.Refused, Other: headA, Refusal: []string{"REFUSE: head"}}

	for name, tc := range map[string]struct {
		answers []merge.Result
		asked   int
		want    func(head string) string
	}{
		"late, then the gated head": {answers: []merge.Result{late}, asked: 2, want: func(string) string { return "report 1  " }},
		"late to the end": {answers: slices.Repeat([]merge.Result{late}, lateReads), asked: lateReads, want: func(head string) string {
			return "report   1:REFUSE: " + lateText(head, headA)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, engine, _ := lateHandRig(t, viewAt(false))
			rig.merger.script["1"] = tc.answers

			_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(rig.call("1", ""))), modeOff())

			require.NoError(t, err)
			assert.Equal(t, tc.want(rig.heads["1"]), rig.reportLine(t))
			assert.Len(t, rig.merger.landed(), tc.asked)
		})
	}
}
