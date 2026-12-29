package flow

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lateLife runs before once, at the start of the first claim of a resume. At that point the resume read the run and holds no claim. took is the token of the last claim.
type lateLife struct {
	*fakeLifecycle

	before func()
	took   string
}

func (l *lateLife) Claim(ctx context.Context, project, item, key string) (string, error) {
	if before := l.before; before != nil {
		l.before = nil
		before()
	}

	owner, err := l.fakeLifecycle.Claim(ctx, project, item, key)
	l.took = owner

	return owner, err
}

// gaveBack requires that the client released the claim that it took, and that its state folder holds no token of it.
func (l *lateLife) gaveBack(t *testing.T, client *Client) {
	t.Helper()
	require.NotEmpty(t, l.took, "the resume took a claim")
	require.Contains(t, l.releasedBy(), l.took)

	saved, err := savedOwner(client.dir, testRun)
	require.NoError(t, err)
	require.NotEqual(t, l.took, saved)
}

// lateSteps runs after once, when the first read of the steps of a run is done. A resume that found no claim in that read takes none.
type lateSteps struct {
	dbos.Client

	after func()
}

func (s *lateSteps) GetWorkflowSteps(_ dbos.Client, id string, opts ...dbos.GetWorkflowStepsOption) ([]dbos.StepInfo, error) {
	steps, err := s.Client.GetWorkflowSteps(s.Client, id, opts...)

	if after := s.after; after != nil {
		s.after = nil
		after()
	}

	return steps, err
}

// secondFlow has a wait that times out, a command after it, and a command that fails.
const secondFlow = "r = wait(name = \"ask\", question = \"What now?\", timeout = \"1s\")\ncommand(run = [\"after\", str(r.timed_out)])\n" + staleOwn

// cancelAtChild cancels the run while its command "child" is open, and waits for the end of the run.
func (r *halfRig) cancelAtChild(t *testing.T, client *Client, starts int) {
	t.Helper()

	waitOn(t, condition(func() bool { return r.starts("child", testItem) == starts }))
	require.NoError(t, client.Cancel(testItem))

	for range 3 {
		r.h.tick(t)
	}

	require.Error(t, r.ends(t, testRun))
	r.release()
}

// secondStops bring the run to the state that both resumes read.
var secondStops = map[string]func(t *testing.T, rig *halfRig, flow string){
	"a failed run": func(t *testing.T, rig *halfRig, flow string) {
		t.Helper()
		rig.setFails([]string{testItem}, 1)
		rig.start(t, flow)
	},
	"a canceled run": func(t *testing.T, rig *halfRig, flow string) {
		t.Helper()
		rig.keepOpen(t)
		rig.file = flowFile(t, flow, againPrompt)
		rig.engine, rig.client = rig.h.engine(t), rig.h.client(t, testVersion)
		done := runInBackground2(rig.engine, rig.file)
		rig.cancelAtChild(t, rig.client, 1)
		require.Error(t, receive(t, done).err)
	},
}

// secondEnd is how the run ends after the first resume, and the command that the refusal of the second resume names.
type secondEnd struct {
	state RunState
	next  string
	run   func(t *testing.T, rig *halfRig, first *Client)
}

var secondEnds = []secondEnd{
	{runDone, "beehest run " + testItem, func(t *testing.T, rig *halfRig, first *Client) {
		t.Helper()
		require.NoError(t, first.Resume(testItem))
		require.NoError(t, rig.ends(t, testRun))
	}},
	{runFailed, "beehest resume " + testItem, func(t *testing.T, rig *halfRig, first *Client) {
		t.Helper()
		rig.setFails([]string{testItem}, 2)
		require.NoError(t, first.Resume(testItem))
		require.ErrorContains(t, rig.ends(t, testRun), nthFailure(testItem, 2))
	}},
	{runCancelled, "beehest resume " + testItem, func(t *testing.T, rig *halfRig, first *Client) {
		t.Helper()
		rig.keepOpen(t)
		require.NoError(t, first.Resume(testItem))
		rig.cancelAtChild(t, first, 2)
	}},
}

// secondCommand is a command that resumes a run: the build that gives it, whether it moves the run to the file as it is now, and the flag that its refusal names.
type secondCommand struct {
	version string
	file    bool
	flag    string
}

// secondCommands are the three commands that resume the run. A move to this build reads a run that another build started.
var secondCommands = map[string]secondCommand{
	"plain":           {version: testVersion},
	"--on-this-file":  {version: testVersion, file: true},
	"--on-this-build": {version: otherBuild, flag: " --on-this-build"},
}

// secondSeen is the run as the first resume left it.
type secondSeen struct {
	row          dbos.WorkflowStatus
	after, child int
}

func (r *halfRig) seen(t *testing.T, client *Client) secondSeen {
	t.Helper()

	return secondSeen{row: storedRun(t, client, testRun), after: r.starts("after", testItem), child: r.starts("child", testItem)}
}

// left requires that the second resume was refused with the state and the next command, and that it changed nothing.
func (r *halfRig) left(t *testing.T, err error, client *Client, was secondSeen, end secondEnd, next string) {
	t.Helper()

	if assert.ErrorIs(t, err, ErrWrongState, "the second resume is refused") {
		require.ErrorContains(t, err, "another process changed "+testRun+" during the resume, and it is now "+string(end.state))
		require.ErrorContains(t, err, "Run "+next+" ")
	} else if storedRun(t, client, testRun).ApplicationVersion == testVersion {
		t.Logf("the run ended again with: %v", r.ends(t, testRun))
	}

	now := r.seen(t, client)
	require.Equal(t, was.after, now.after, "no finished command runs again")
	require.Equal(t, was.child, now.child)
	require.Equal(t, was.row.Status, now.row.Status)
	require.Equal(t, was.row.CompletedAt, now.row.CompletedAt, "the run stays as the first resume left it")
}

// goesOn gives the command that the refusal named, on the build of the second resume, and requires that the item ends with success.
func (r *halfRig) goesOn(t *testing.T, end secondEnd, version string) {
	t.Helper()
	require.NoError(t, r.engine.Shutdown(t.Context()))
	r.h.opts.Version = version
	client := r.h.client(t, version)

	if end.state != runDone {
		_, err := client.ResumeRun(testItem, version != testVersion, false)
		require.NoError(t, err)
	}

	r.engine = r.h.engine(t)

	if end.state != runDone {
		require.NoError(t, r.ends(t, testRun))

		return
	}

	_, err := r.engine.RunFile(testItem, testProject, r.file, modeOff())
	require.NoError(t, err)
	require.NoError(t, r.ends(t, runID(testItem, 2)))
}

// resumeSecond stops the run, and runs the whole first resume at the start of the claim of the second one. The second one is refused, and the command that it names works.
func resumeSecond(t *testing.T, rig *halfRig, stop func(t *testing.T, rig *halfRig, flow string), end secondEnd, command secondCommand) {
	t.Helper()

	flow := bodyFlow(secondFlow)
	stop(t, rig, flow)

	// The first resume comes from another state folder, so the locks of the second one do not stop it.
	first, second := rig.h.client(t, testVersion), rig.h.client(t, command.version)
	first.dir = t.TempDir()

	// The second command writes the pin of the changed file before its claim, so the first resume runs on that file too.
	if command.file {
		rig.writeFile(t, flow+"\n# changed\n")
	}

	var was secondSeen

	life := &lateLife{fakeLifecycle: rig.h.life, before: func() {
		end.run(t, rig, first)
		was = rig.seen(t, first)
	}}
	second.give.Lifecycle = life

	_, err := second.ResumeRun(testItem, command.flag != "", command.file)
	next := end.next

	if end.state != runDone {
		next += command.flag
	}

	rig.left(t, err, first, was, end, next)
	life.gaveBack(t, second)
	rig.goesOn(t, end, command.version)
}

// TestResumeSecond_ARunThatEndedSinceTheFirstLookIsNotResumed runs a first resume to its end after the second one read the run and before the second one has the claim.
func TestResumeSecond_ARunThatEndedSinceTheFirstLookIsNotResumed(t *testing.T) {
	t.Parallel()

	for before, stop := range secondStops {
		for _, end := range secondEnds {
			for name, command := range secondCommands {
				t.Run(before+", the first resume ends "+string(end.state)+", "+name, func(t *testing.T) {
					t.Parallel()
					eachStore(t, func(t *testing.T, base *agentRig) {
						t.Helper()

						resumeSecond(t, newHalfRig(t, base, nil), stop, end, command)
					})
				})
			}
		}
	}
}

func (r *halfRig) writeFile(t *testing.T, flow string) {
	t.Helper()
	require.NoError(t, os.WriteFile(r.file, []byte(flow), 0o600))
}

// TestResumeSecond_ARunWithNoClaimIsReadAgainToo has a run that failed at its claim step. Its resume takes no claim, and the first resume ends before the second one writes.
func TestResumeSecond_ARunWithNoClaimIsReadAgainToo(t *testing.T) {
	t.Parallel()

	for _, end := range secondEnds[:2] {
		t.Run("the first resume ends "+string(end.state), func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newHalfRig(t, base, nil)
				rig.h.life.fail("claim", true)
				rig.start(t, bodyFlow(secondFlow))
				rig.h.life.fail("claim", false)

				first, second := rig.h.client(t, testVersion), rig.h.client(t, testVersion)
				first.dir = t.TempDir()

				var was secondSeen

				second.flow = &lateSteps{second.flow, func() {
					// The command of the run did not start yet, so its first run is the one of the first resume.
					if end.state == runFailed {
						rig.setFails([]string{testItem}, 1)
						require.NoError(t, first.Resume(testItem))
						require.ErrorContains(t, rig.ends(t, testRun), nthFailure(testItem, 1))
					} else {
						end.run(t, rig, first)
					}

					was = rig.seen(t, first)
				}}

				err := second.Resume(testItem)
				rig.left(t, err, first, was, end, end.next)
				rig.goesOn(t, end, testVersion)
			})
		})
	}
}

// fail makes the step of the tracker fail, or work again.
func (l *fakeLifecycle) fail(step string, fails bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.failing[step] = fails
}

// TestResumeSecond_TheClaimIsTakenUnderTheProbeLock looks at the lock at the start of the claim, for each command.
func TestResumeSecond_TheClaimIsTakenUnderTheProbeLock(t *testing.T) {
	t.Parallel()

	for name, command := range secondCommands {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				flow, free := bodyFlow(secondFlow), true
				rig := newHalfRig(t, base, nil)
				secondStops["a failed run"](t, rig, flow)

				if command.file {
					rig.writeFile(t, flow+"\n# changed\n")
				}

				client := rig.h.client(t, command.version)
				client.give.Lifecycle = &lateLife{fakeLifecycle: rig.h.life, before: func() {
					probe := lockFile(client.dir, probeLockName)

					var err error

					free, err = probe.TryLock()
					assert.NoError(t, errors.Join(err, probe.Unlock()))
				}}

				_, err := client.ResumeRun(testItem, command.flag != "", command.file)
				require.NoError(t, err)
				require.False(t, free, "another process cannot take probe.lock during the claim")
			})
		})
	}
}

// TestResumeSecond_ARunThatNoOneChangedIsResumed is the control: the same three commands with no other resume.
func TestResumeSecond_ARunThatNoOneChangedIsResumed(t *testing.T) {
	t.Parallel()

	for before, stop := range secondStops {
		for name, command := range secondCommands {
			t.Run(before+", "+name, func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					flow := bodyFlow(secondFlow)
					rig := newHalfRig(t, base, nil)
					stop(t, rig, flow)
					require.NoError(t, rig.engine.Shutdown(t.Context()))

					if command.file {
						rig.writeFile(t, flow+"\n# changed\n")
					}

					rig.h.opts.Version = command.version
					_, err := rig.h.client(t, command.version).ResumeRun(testItem, command.flag != "", command.file)
					require.NoError(t, err)

					rig.engine = rig.h.engine(t)
					require.NoError(t, rig.ends(t, testRun))
					require.Equal(t, 2, rig.starts("child", testItem))
				})
			})
		}
	}
}

// refusedReads refuses the reads that the function in makes. It lets the reads of the functions in not through.
type refusedReads struct {
	dbos.Client

	in  string
	not []string
}

func (r *refusedReads) ListWorkflows(_ dbos.Client, opts ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	if calledFrom(".(*Client)."+r.in) && !slices.ContainsFunc(r.not, func(name string) bool { return calledFrom(".(*Client)." + name) }) {
		return nil, errSpy
	}

	return r.Client.ListWorkflows(r.Client, opts...)
}

// TestResumeSecond_AResumeThatCannotReadTheRunAgainGivesTheClaimBack refuses the read after the claim, and the read of the state that the refusal names.
func TestResumeSecond_AResumeThatCannotReadTheRunAgainGivesTheClaimBack(t *testing.T) {
	t.Parallel()

	for _, in := range []string{"requireSameEnd", "changedRun"} {
		t.Run(in, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newHalfRig(t, base, nil)
				secondStops["a failed run"](t, rig, bodyFlow(secondFlow))

				first, second := rig.h.client(t, testVersion), rig.h.client(t, testVersion)
				first.dir = t.TempDir()
				second.flow = &refusedReads{Client: second.flow, in: in}

				life := &lateLife{fakeLifecycle: rig.h.life}
				second.give.Lifecycle = life

				if in == "changedRun" {
					life.before = func() { secondEnds[1].run(t, rig, first) }
				}

				require.ErrorIs(t, second.Resume(testItem), errSpy)
				life.gaveBack(t, second)
				require.NoError(t, first.Resume(testItem))
				require.NoError(t, rig.ends(t, testRun))
			})
		})
	}
}

// TestResumeSecond_AMoveThatCannotReadTheCanceledRunSaysHowToGoOn refuses the read between the cancel of an open run and its reopen. The command of the error works.
func TestResumeSecond_AMoveThatCannotReadTheCanceledRunSaysHowToGoOn(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	file := onThisFileRun(t, h, acc933Frontier)
	acc933Write(t, file, acc933Frontier+"    now()\n")

	client := h.client(t, testVersion)
	client.flow = &refusedReads{client.flow, "reopenCanceled", []string{"reopenHeld"}}

	err := client.ResumeOnThisFile(testItem)
	require.ErrorIs(t, err, errSpy)
	require.ErrorContains(t, err, "run "+testRun+" is now canceled")
	require.ErrorContains(t, err, "Run beehest resume "+testItem+" --on-this-build again")

	again := h.client(t, testVersion)
	require.Equal(t, dbos.WorkflowStatusCancelled, storedRun(t, again, testRun).Status)

	_, err = again.ResumeRun(testItem, true, false)
	require.NoError(t, err)
	require.Equal(t, dbos.WorkflowStatusEnqueued, storedRun(t, again, testRun).Status)
}
