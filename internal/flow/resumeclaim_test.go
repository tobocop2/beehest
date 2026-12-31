package flow

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/claim"
	"github.com/tobocop2/beehest/internal/store/local"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// rowBeats renews the claims in the claim rows of the database, and counts the renewals. onBeat, when set, runs at the start of each renewal.
type rowBeats struct {
	claims *claim.Claims
	onBeat func()

	mu    sync.Mutex
	count int
}

func (b *rowBeats) Beat(ctx context.Context, _, owner string) (string, error) {
	if b.onBeat != nil {
		b.onBeat()
	}

	b.mu.Lock()
	b.count++
	b.mu.Unlock()

	return b.claims.Beat(ctx, owner)
}

func (b *rowBeats) Renewed(ctx context.Context, _, owner, item string) (time.Time, error) {
	return b.claims.Renewed(ctx, owner, item)
}

func (b *rowBeats) beats() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.count
}

// rowRig is a half rig whose engines and clients take, renew and give back their claims in the claim rows of the database.
type rowRig struct {
	*halfRig

	life *keyedLife
	rows *local.Store
}

// claimedFlow has a command that ends well before the command "child", which fails or stays open.
var claimedFlow = bodyFlow("command(run = [\"before\"])\n" + staleOwn)

func newRowRig(t *testing.T, base *agentRig) *rowRig {
	t.Helper()

	rig := &rowRig{halfRig: newHalfRig(t, base, nil)}
	rig.life, rig.rows = keyedLifeOf(t, rig.agentRig, 0)
	rig.file = flowFile(t, claimedFlow, againPrompt)

	return rig
}

// launch starts an engine on the claim rows. dir names another state folder than the one of the rig, when it is set.
func (r *rowRig) launch(t *testing.T, dir string) {
	t.Helper()

	r.engine = r.h.engineWith(t, func(e *Engine) {
		e.deps.Lifecycle, e.deps.Beats = r.life, &rowBeats{claims: r.life.claims}
		if dir != "" {
			e.dir = dir
		}
	})
}

// failed runs the flow until the command "child" fails, and stops the engine.
func (r *rowRig) failed(t *testing.T) {
	t.Helper()

	r.setFails([]string{testItem}, 1)
	r.launch(t, "")

	_, err := r.engine.RunFile(testItem, testProject, r.file, modeOff())
	require.ErrorContains(t, err, nthFailure(testItem, 1))
	require.Empty(t, holdersOf(t, r.rows), "the failed run gave its claim back")
	require.NoError(t, r.engine.Shutdown(t.Context()))
}

// failedToClaim runs the flow until its claim step fails, and stops the engine.
func (r *rowRig) failedToClaim(t *testing.T) {
	t.Helper()

	r.life.fail("claim", true)
	r.launch(t, "")

	_, err := r.engine.RunFile(testItem, testProject, r.file, modeOff())
	require.ErrorIs(t, err, errFake)
	require.NoError(t, r.engine.Shutdown(t.Context()))
	r.life.fail("claim", false)
}

// folder is a client on the claim rows with the state folder of the rig, or with a folder of its own.
func (r *rowRig) folder(t *testing.T, own bool) *resumer {
	t.Helper()

	from := resumerOf(t, r.agentRig)
	from.client.give.Beats = &rowBeats{claims: from.life.claims}

	if own {
		from.client.dir = t.TempDir()
	}

	return from
}

// finishes requires that the resumed run ends well, see frees.
func (r *rowRig) finishes(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, r.frees(t, dir))
}

// frees runs the resumed run to its end on an engine with the state folder dir, and returns the error of the run. The finished command ran once, and no one holds the item then.
func (r *rowRig) frees(t *testing.T, dir string) error {
	t.Helper()
	r.launch(t, dir)

	ended := r.ends(t, testRun)

	require.Equal(t, 1, r.starts("before", testItem), "the finished command runs once")
	require.Empty(t, holdersOf(t, r.rows), "the end of the run frees the item")
	require.NoError(t, r.engine.Shutdown(t.Context()))

	return ended
}

func TestResumeClaim_ARunThatFailedAtItsClaimGivesTheClaimBack(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.failedToClaim(t)

		assert.Len(t, rig.life.takes(), 1, "the store took the claim, and the run got an error for it")
		assert.Empty(t, holdersOf(t, rig.rows))
	})
}

func TestResumeClaim_ARunThatNeverHadAClaimIsHeldByItsResume(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.failedToClaim(t)

		first, other := rig.folder(t, false), rig.folder(t, true)

		var refused error

		first.spy.onRewind = func() { refused = other.client.Resume(testItem) }

		require.NoError(t, first.client.Resume(testItem))
		require.ErrorContains(t, refused, "is held by session-", "a resume from another folder comes before the run opens")
		require.Len(t, holdersOf(t, rig.rows), 1)

		rig.finishes(t, "")
	})
}

func TestResumeClaim_AResumeWhoseClaimAnswerWasLostWorksWhenItIsRunAgain(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.failed(t)

		first := rig.folder(t, false)
		first.life.after = func(context.Context) error { return context.DeadlineExceeded }

		require.ErrorIs(t, first.client.Resume(testItem), context.DeadlineExceeded)

		held := holdersOf(t, rig.rows)
		require.Len(t, held, 1, "the store holds the claim whose answer was lost")
		require.ErrorContains(t, rig.folder(t, true).client.Resume(testItem), "is held by "+held[0])

		require.NoError(t, first.client.Resume(testItem))
		require.Equal(t, held, holdersOf(t, rig.rows), "the same command takes up its own claim")

		rig.finishes(t, "")
	})
}

func TestResumeClaim_ACancelDuringTheFirstClaimFreesTheItem(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.life.stopAt = 1
		rig.launch(t, "")

		done := runInBackground2(rig.engine, rig.file)

		receive(t, rig.life.taken)
		require.Len(t, holdersOf(t, rig.rows), 1)

		work := filepath.Join(rig.dir, "work.txt")
		require.NoError(t, os.WriteFile(work, []byte("the work of a person"), 0o600))
		require.NoError(t, rig.folder(t, false).client.Cancel(testItem))

		for range 3 {
			rig.h.tick(t)
		}

		require.Error(t, receive(t, done).err)
		waitOn(t, condition(func() bool { return len(holdersOf(t, rig.rows)) == 0 }))
		assert.FileExists(t, work)
	})
}

// resumeStops are the points at which a resume can stop after it saved its token. A stopped resume gives nothing back.
var resumeStops = map[string]func(t *testing.T, r *resumer){
	"before the claim": func(t *testing.T, r *resumer) {
		t.Helper()

		r.client.give.Lifecycle = refusingLife{r.life}
		require.ErrorIs(t, r.client.Resume(testItem), errHalfway)
		r.client.give.Lifecycle = r.life
	},
	"after the claim": func(t *testing.T, r *resumer) {
		t.Helper()

		r.life.after = func(context.Context) error { return errHalfway }
		require.ErrorIs(t, r.client.Resume(testItem), errHalfway)
	},
	"before the note": func(t *testing.T, r *resumer) {
		t.Helper()

		r.killed(t, func() { r.spy.failNote = true })
		r.spy.failNote = false
	},
	"before the rewind": func(t *testing.T, r *resumer) {
		t.Helper()

		r.killed(t, func() { r.spy.failRewind = true })
		r.spy.failRewind = false
	},
}

// refusingLife ends each take before it reaches the claim rows.
type refusingLife struct{ *rowLife }

func (refusingLife) Claim(context.Context, string, string, string) (string, error) {
	return "", errHalfway
}

// keepingLife gives no claim back, as a killed command does.
type keepingLife struct{ *rowLife }

func (keepingLife) Release(context.Context, string, string, string) error { return nil }

// killed runs a resume that stops at a write of the store, and leaves its claim and its token as a killed command does.
func (r *resumer) killed(t *testing.T, stop func()) {
	t.Helper()

	owner := ""
	r.life.after = func(context.Context) error {
		var err error

		owner, err = savedOwner(r.client.dir, testRun)

		return err
	}
	r.client.give.Lifecycle = keepingLife{r.life}

	stop()
	require.Error(t, r.client.Resume(testItem))
	require.NotEmpty(t, owner, "the resume took its claim")
	require.NoError(t, saveOwner(r.client.dir, testRun, owner))

	r.client.give.Lifecycle = r.life
}

// besideResume are the commands that come while a stopped resume holds the item. Each says whether the claim of the stopped resume stays.
var besideResume = map[string]struct {
	keeps bool
	run   func(t *testing.T, rig *rowRig, stopped *resumer)
}{
	"nothing": {true, func(t *testing.T, _ *rowRig, _ *resumer) { t.Helper() }},
	"a cancel": {false, func(t *testing.T, _ *rowRig, stopped *resumer) {
		t.Helper()
		require.NoError(t, stopped.client.Cancel(testItem))
	}},
	"a gate hold": {true, func(t *testing.T, _ *rowRig, stopped *resumer) {
		t.Helper()
		require.Error(t, stopped.client.HoldGate(testItem), "a run that ended has no gate to hold")
	}},
	"a gate release": {true, func(t *testing.T, _ *rowRig, stopped *resumer) {
		t.Helper()
		require.Error(t, stopped.client.ReleaseGate(testItem), "a run that ended has no held gate")
	}},
	"an engine that starts": {true, func(t *testing.T, rig *rowRig, _ *resumer) {
		t.Helper()
		rig.launch(t, "")
		rig.h.tick(t)
		require.NoError(t, rig.engine.Shutdown(t.Context()))
	}},
}

// TestResumeClaim_AStoppedResumeDoesNotBlockTheItem stops the resume at each point, runs each other command, and then runs the resume again. The same resume always goes on, and the worktree keeps its changes.
func TestResumeClaim_AStoppedResumeDoesNotBlockTheItem(t *testing.T) {
	t.Parallel()

	for at, stop := range resumeStops {
		for name, beside := range besideResume {
			t.Run(at+", then "+name, func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					rig := newRowRig(t, base)
					rig.failed(t)

					work := filepath.Join(rig.dir, "work.txt")
					require.NoError(t, os.WriteFile(work, []byte("work"), 0o600))

					stopped := rig.folder(t, false)
					stop(t, stopped)

					held := holdersOf(t, rig.rows)
					beside.run(t, rig, stopped)

					if !beside.keeps {
						held = []string{}
					}

					require.Equal(t, held, holdersOf(t, rig.rows))
					require.FileExists(t, work)
					require.NoError(t, stopped.client.Resume(testItem))
					require.Len(t, holdersOf(t, rig.rows), 1)

					// A canceled run can replay its recorded failure, so only its claim is of interest here.
					ended := rig.frees(t, "")
					if beside.keeps {
						require.NoError(t, ended)
					}

					require.FileExists(t, work)
				})
			})
		}
	}
}

// TestResumeClaim_AResumeFromAnotherFolderNeverTakesTheClaimOfAStoppedOne has two state folders on one store, as two machines have.
func TestResumeClaim_AResumeFromAnotherFolderNeverTakesTheClaimOfAStoppedOne(t *testing.T) {
	t.Parallel()

	for at, stop := range resumeStops {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newRowRig(t, base)
				rig.failed(t)

				stopped, other := rig.folder(t, false), rig.folder(t, true)
				stop(t, stopped)

				held := holdersOf(t, rig.rows)
				if len(held) == 0 {
					require.NoError(t, other.client.Resume(testItem), "no one holds the item")
					rig.finishes(t, other.client.dir)

					return
				}

				require.ErrorContains(t, other.client.Resume(testItem), "is held by "+held[0])
				require.Equal(t, held, holdersOf(t, rig.rows))

				saved, err := savedOwner(other.client.dir, testRun)
				require.NoError(t, err)
				require.Empty(t, saved, "the refused resume leaves no token")

				require.NoError(t, stopped.client.Resume(testItem))
				rig.finishes(t, "")
			})
		})
	}
}

// TestResumeClaim_ACancelMarkOfAStoppedResumeNeverFreesTheNextResume has a cancel whose give-back did not run yet. The next resume is refused until the give-back ran, and its own claim is never given back.
func TestResumeClaim_ACancelMarkOfAStoppedResumeNeverFreesTheNextResume(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.failed(t)

		stopped := rig.folder(t, false)
		resumeStops["after the claim"](t, stopped)

		held, err := savedOwner(stopped.client.dir, testRun)
		require.NoError(t, err)

		mark := cancelMark{ItemInput: ItemInput{Item: testItem, Project: testProject}, Owner: held}
		require.NoError(t, markCancel(stopped.client.flow, testRun, mark))

		require.ErrorContains(t, stopped.client.Resume(testItem), "is held by session-"+held)

		saved, err := savedOwner(stopped.client.dir, testRun)
		require.NoError(t, err)
		require.Equal(t, held, saved, "the refused resume puts the earlier token back")

		require.NoError(t, stopped.client.giveBack(t.Context(), mark.attempt(testRun)))
		require.Empty(t, holdersOf(t, rig.rows))
		require.NoError(t, stopped.client.Resume(testItem))
		rig.finishes(t, "")
	})
}

// TestResumeClaim_ALateSecondGiveBackLeavesTheClaimOfTheNextResume runs the give-back of one cancel twice, as a client and the engine of another machine can do.
// The next resume stops after its claim, so the same command must still find that claim after the late give-back.
func TestResumeClaim_ALateSecondGiveBackLeavesTheClaimOfTheNextResume(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.failed(t)

		stopped, late := rig.folder(t, false), rig.folder(t, true)
		resumeStops["after the claim"](t, stopped)

		first, err := savedOwner(stopped.client.dir, testRun)
		require.NoError(t, err)
		require.Equal(t, []string{"session-" + first}, holdersOf(t, rig.rows))

		require.NoError(t, stopped.client.Cancel(testItem))
		require.Empty(t, holdersOf(t, rig.rows))
		resumeStops["after the claim"](t, stopped)

		held := holdersOf(t, rig.rows)
		require.Len(t, held, 1)

		mark := cancelMark{ItemInput: ItemInput{Item: testItem, Project: testProject}, Owner: first}
		require.ErrorContains(t, late.client.giveBack(t.Context(), mark.attempt(testRun)), "is held by "+held[0])
		require.Equal(t, held, holdersOf(t, rig.rows), "the claim of the next resume stays")

		require.NoError(t, stopped.client.Resume(testItem))
		require.Equal(t, held, holdersOf(t, rig.rows), "the same resume finds its own claim")

		// A canceled run can replay its recorded failure, so only its claim is of interest here.
		t.Logf("the resumed run ended with: %v", rig.frees(t, ""))
	})
}

// TestResumeClaim_ARunThatWasCanceledWithNoCancelIDStillResumes takes the id of the cancel off the run, as a run that an earlier build canceled has none.
func TestResumeClaim_ARunThatWasCanceledWithNoCancelIDStillResumes(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.failed(t)

		stopped := rig.folder(t, false)
		require.NoError(t, stopped.client.Cancel(testItem))
		require.NoError(t, dbos.SetWorkflowAttributes(stopped.client.flow, testRun, map[string]any{cancelIDAttribute: nil}, dbos.WithMergeAttributes()))

		resumeStops["after the claim"](t, stopped)
		held := holdersOf(t, rig.rows)
		require.Len(t, held, 1)

		require.NoError(t, stopped.client.Resume(testItem))
		require.Equal(t, held, holdersOf(t, rig.rows), "the same resume finds its own claim")

		// A canceled run can replay its recorded failure, so only its claim is of interest here.
		t.Logf("the resumed run ended with: %v", rig.frees(t, ""))
	})
}

// TestResumeClaim_ALongReopenKeepsTheClaim holds the reopen until the claim and the age of its token were renewed, as the reopen of a large tree does.
func TestResumeClaim_ALongReopenKeepsTheClaim(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.failed(t)

		slow := rig.folder(t, false)
		slow.client.give.Clock.Poll = time.Millisecond
		beats := &rowBeats{claims: slow.life.claims}
		slow.client.give.Beats = beats

		slow.spy.onRewind = func() {
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(ownerPath(slow.client.dir, testRun), old, old); err != nil {
				t.Errorf("age the saved token: %v", err)
			}

			waitOn(t, condition(func() bool {
				saved, found, err := savedOwnerAge(slow.client.dir, testRun)

				return err == nil && found && saved.After(old.Add(time.Minute)) && beats.beats() > 1
			}))
		}

		require.NoError(t, slow.client.Resume(testItem))

		after := beats.beats()

		time.Sleep(20 * time.Millisecond) // a renewal that did not end with the resume beats in this time
		assert.Equal(t, after, beats.beats(), "the engine renews the claim after the resume")
		rig.finishes(t, "")
	})
}

func TestRenewClaim_ARenewalThatFailsOrFindsNoClaimLeavesTheToken(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	client := h.client(t, testVersion)
	old := time.Now().Add(-time.Hour)

	require.NoError(t, saveOwner(client.dir, testRun, "owner"))
	require.NoError(t, os.Chtimes(ownerPath(client.dir, testRun), old, old))

	h.beats.failFor, h.beats.err = "owner", errFake
	require.ErrorIs(t, client.renewClaim(t.Context(), testProject, testRun, "owner"), errFake)

	h.beats.text, h.beats.err = "the claim is gone", nil
	require.NoError(t, client.renewClaim(t.Context(), testProject, testRun, "owner"))

	h.beats.failFor = ""
	require.NoError(t, client.renewClaim(t.Context(), testProject, testRun, "another"), "the token of another claim is not touched")

	saved, _, err := savedOwnerAge(client.dir, testRun)
	require.NoError(t, err)
	assert.WithinDuration(t, old, saved, time.Minute)

	require.NoError(t, client.renewClaim(t.Context(), testProject, testRun, "owner"))

	saved, _, err = savedOwnerAge(client.dir, testRun)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), saved, time.Minute)
}

// TestResumeClaim_AResumeWhileTheStoppedAgentStillEndsFinishesTheRun resumes a canceled run while its agent has not ended yet.
func TestResumeClaim_AResumeWhileTheStoppedAgentStillEndsFinishesTheRun(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.file = flowFile(t, bodyFlow("command(run = [\"before\"])\n"+againCall("a", "")), againPrompt)

		working, goOn := make(chan struct{}), make(chan struct{})
		end := sync.OnceFunc(func() { close(goOn) })
		t.Cleanup(end)

		// The first agent does not end when its context ends.
		first := sync.OnceFunc(func() { close(working); <-goOn })
		rig.h.agents.talk = func(context.Context, AgentRequest) { first() }

		rig.launch(t, "")
		done := runInBackground2(rig.engine, rig.file)

		receive(t, working)

		client := rig.folder(t, false).client
		require.NoError(t, client.Cancel(testItem))
		rig.h.tick(t)

		resumed := make(chan error, 1)
		go func() { resumed <- client.Resume(testItem) }()

		time.Sleep(100 * time.Millisecond) // the resume starts while the agent works: it ends only after end
		end()

		err := receive(t, resumed)

		for range 2 {
			rig.h.tick(t)
		}

		if err != nil {
			t.Logf("the resume was refused while the agent ended: %v", err)
			waitOn(t, condition(func() bool { return len(holdersOf(t, rig.rows)) == 0 }))
			require.NoError(t, client.Resume(testItem), "the next resume works")
		}

		receive(t, done)
		require.NoError(t, rig.ends(t, testRun))
		require.Equal(t, 1, rig.starts("before", testItem))
		waitOn(t, condition(func() bool { return len(holdersOf(t, rig.rows)) == 0 }))
	})
}

// TestResumeClaim_AnEngineThatWakesInItsClaimLeavesTheClaimOfTheNextEngine stops the first engine between the take and its record while a second engine goes on with the run under the same claim.
// On SQLite the lock of the state folder refuses the second engine, so the test needs Postgres.
func TestResumeClaim_AnEngineThatWakesInItsClaimLeavesTheClaimOfTheNextEngine(t *testing.T) {
	t.Parallel()

	base := newAgentRig(t)
	base.h.opts.Database = storetest.NewPostgres(t)
	base.h.fresh(t)

	rig := newRowRig(t, base)
	rig.keepOpen(t)

	wire, behind := through(t, base.h.opts.Database)
	opts := base.h.opts
	opts.Database = behind

	paused := resumerOf(t, rig.agentRig).life
	taken, wake := make(chan struct{}), make(chan struct{})
	paused.after = func(context.Context) error {
		close(taken)
		<-wake

		return nil
	}

	deps := base.h.deps()
	deps.Lifecycle = paused
	first, err := NewEngine(t.Context(), opts, deps)
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	done := runInBackground2(first, rig.file)

	receive(t, taken)

	held := holdersOf(t, rig.rows)
	require.Len(t, held, 1)

	wire.end()
	soon(t, func() bool { return lockSession(t, base.h.opts.Database) == 0 }, "the server frees the lock")
	rig.h.opts.StateDir = filepath.Join(t.TempDir(), "state")
	rig.h.opts.Database = sameDatabase(t, base.h.opts.Database)
	rig.launch(t, "")
	waitOn(t, condition(func() bool { return rig.starts("child", testItem) == 1 }))

	wire.mend()
	close(wake)
	receive(t, first.Lost())
	require.Error(t, first.Shutdown(context.WithoutCancel(t.Context())))
	require.Error(t, receive(t, done).err)

	assert.Equal(t, held, holdersOf(t, rig.rows), "the second engine keeps the claim")
	assert.Equal(t, dbos.WorkflowStatusPending, storedRun(t, rig.engine.asClient(), testRun).Status)

	rig.release()
	require.NoError(t, rig.ends(t, testRun))
	assert.Equal(t, 1, rig.starts("before", testItem))
	assert.Equal(t, 1, rig.starts("child", testItem), "the first engine does no work")
	assert.Empty(t, holdersOf(t, rig.rows))
}
