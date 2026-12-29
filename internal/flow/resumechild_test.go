package flow

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"
)

const (
	childOne = "item-21-r1"
	childTwo = "item-22-r1"
)

// childStarts counts the starts of the command "child" of an item: those that ended well, which the fake records, and those that failed, of the fails that the test gave.
func (r *staleRig) childStarts(item string, given int) int {
	r.mu.Lock()
	n := given - r.childFails[item]
	r.mu.Unlock()

	r.h.commands.mu.Lock()
	defer r.h.commands.mu.Unlock()

	for _, q := range r.h.commands.requests {
		if q.Item == item && q.Run[0] == "child" {
			n++
		}
	}

	return n
}

// putFile writes the text as the workflow file, with the new command in each child.
func (r *staleRig) putFile(t *testing.T, text string) {
	t.Helper()
	require.NoError(t, os.WriteFile(r.file, []byte(strings.ReplaceAll(text, staleNew, "    command(run = [\"new\"])\n")), 0o600))
}

func (r *staleRig) status(t *testing.T, id string) dbos.WorkflowStatusType {
	t.Helper()

	row, err := r.client.row(id)
	require.NoError(t, err)

	return row.Status
}

// TestResumeChild_OnlyAMoveOpensAChildThatTheUserCanceled shows both commands: a plain resume leaves the canceled child, and a move to a changed file that still starts it runs it on that file.
func TestResumeChild_OnlyAMoveOpensAChildThatTheUserCanceled(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newStaleRig(t, base, bodyFlow(fmt.Sprintf(staleFan, "one", `"21"`, "w", "")+staleOwn)+staleWorker, map[string]int{"21": 1, testItem: 2})
		require.NoError(t, rig.client.Cancel("21"))

		require.NoError(t, rig.client.Resume(testItem))
		require.ErrorContains(t, rig.ends(t, testRun), "fake failure")
		require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, childRun))
		require.Equal(t, 1, rig.childStarts("21", 1))

		rig.write(t)
		require.NoError(t, rig.client.ResumeOnThisFile(testItem))
		require.NoError(t, rig.ends(t, testRun))
		require.Equal(t, dbos.WorkflowStatusSuccess, rig.status(t, childRun))
		require.Equal(t, 2, rig.childStarts("21", 1))
		rig.onNewFile(t, "21")
	})
}

// TestResumeChild_AChildThatTheFileStartsNoLongerStaysAsItEnded changes the file three times. No changed file starts the child 22.
func TestResumeChild_AChildThatTheFileStartsNoLongerStaysAsItEnded(t *testing.T) {
	t.Parallel()

	for name, canceled := range map[string]bool{"it failed": false, "the user canceled it": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				two := "    " + fmt.Sprintf(staleFan, "two", `"22"`, "w", "")
				flow := bodyFlow(fmt.Sprintf(staleFan, "one", `"21"`, "w", "")+fmt.Sprintf(staleFan, "two", `"22"`, "w", "")+staleOwn) + staleWorker
				require.Contains(t, flow, two)

				rig := newStaleRig(t, base, flow, map[string]int{"21": 1, "22": 9, testItem: 4})

				if canceled {
					require.NoError(t, rig.client.Cancel("22"))
				}

				before, ended := rig.childStarts("22", 9), rig.status(t, childTwo)

				for n := range 3 {
					rig.putFile(t, strings.Replace(flow, two, "", 1)+strings.Repeat("# edit\n", n))
					require.NoError(t, rig.client.ResumeOnThisFile(testItem))
					require.ErrorContains(t, rig.ends(t, testRun), "fake failure")
					require.Error(t, rig.ends(t, childTwo))
				}

				require.Equal(t, 2, rig.childStarts("21", 1), "the child that the file still starts ran again once")
				require.Equal(t, before, rig.childStarts("22", 9), "the starts of the child that the file starts no longer")
				require.Equal(t, ended, rig.status(t, childTwo))
			})
		})
	}
}

// TestResumeChild_AChildOfAChildThatTheFileStartsNoLongerStaysAsItEnded removes the start of a child one level further down.
func TestResumeChild_AChildOfAChildThatTheFileStartsNoLongerStaysAsItEnded(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		below := "    " + fmt.Sprintf(staleFan, "below", `"22"`, "w", "")
		first := "    " + fmt.Sprintf(staleFan, "first", `"23"`, "w", "")
		flow := bodyFlow(fmt.Sprintf(staleFan, "done", `"21"`, "up", "")+fmt.Sprintf(staleFail, "done")) + staleWorker + "\ndef up(item):\n" + first + below + "    " + staleOwn
		rig := newStaleRig(t, base, flow, map[string]int{"21": 1, "22": 9, "23": 1})
		before := rig.childStarts("22", 9)

		rig.putFile(t, strings.Replace(flow, below, "", 1))
		require.NoError(t, rig.client.ResumeOnThisFile(testItem))
		require.NoError(t, rig.ends(t, testRun))
		require.Error(t, rig.ends(t, childTwo))
		require.Equal(t, before, rig.childStarts("22", 9), "the starts of the child that the file starts no longer")
		require.Equal(t, 2, rig.childStarts("23", 1), "the child that the file still starts ran again once")
	})
}

// forkedStale runs a flow, whose body starts its children and reads them into done, to its failure and forks the run after that read.
func forkedStale(t *testing.T, base *agentRig, body, end string) (*staleRig, string) {
	t.Helper()

	flow := bodyFlow(body+"command(name = \"mid\", run = [\"mid\"])\n"+end) + staleWorker
	rig := newStaleRig(t, base, flow, map[string]int{"21": 1, "22": 1, testItem: 2})

	steps, err := dbos.GetWorkflowSteps(rig.client.flow, testRun)
	require.NoError(t, err)

	at := slices.IndexFunc(steps, func(step dbos.StepInfo) bool { return strings.HasPrefix(step.StepName, "command:mid") })
	require.GreaterOrEqual(t, at, 0)

	from, _, _ := strings.Cut(steps[at].StepName, "/")
	id, err := rig.client.Fork(ForkRequest{Run: testRun, Step: from})
	require.NoError(t, err)
	require.Error(t, rig.ends(t, id), "the fork reads the failure that it copied, or fails at its own command")

	return rig, id
}

// TestResumeChild_AForkPlansALaterSpawnAgainWithTheChildOfItsOrigin has two spawn calls. The resume of the fork goes back to the start of the first child, so it plans the second call again.
func TestResumeChild_AForkPlansALaterSpawnAgainWithTheChildOfItsOrigin(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		body := "one = spawn(items = [\"21\"], entry = \"w\")\ntwo = spawn(items = [\"22\"], entry = \"w\")\ndone = gather(one.runs + two.runs)\n"
		rig, id := forkedStale(t, base, body, fmt.Sprintf(staleFail, "done"))

		require.NoError(t, rig.client.Resume(testItem))
		require.NoError(t, rig.ends(t, id), "the run")

		for item, child := range map[string]string{"21": childOne, "22": childTwo} {
			require.NoError(t, rig.ends(t, child), "the child of the first run")
			require.Equal(t, 2, rig.childStarts(item, 1))
		}
	})
}

// resumeFork resumes a fork whose child 21 failed in the run that it was forked from. changed puts a changed file in place, and refused gives a plain resume first, which refuses that file.
func resumeFork(t *testing.T, base *agentRig, end string, changed, refused bool) {
	t.Helper()

	rig, id := forkedStale(t, base, fmt.Sprintf(staleFan, "done", `"21"`, "w", ""), end)
	resume := rig.client.Resume

	if changed {
		rig.write(t)

		resume = rig.client.ResumeOnThisFile
	}

	if refused {
		require.NoError(t, rig.client.Resume(testItem))
		require.ErrorContains(t, rig.ends(t, id), "changed since the run started")
		require.Error(t, rig.ends(t, childOne))
	}

	require.NoError(t, resume(testItem))
	require.NoError(t, rig.ends(t, id), "the run")
	require.NoError(t, rig.ends(t, childOne), "the child")
	require.Equal(t, 2, rig.childStarts("21", 1))

	if changed {
		rig.onNewFile(t, "21")
	}
}

// TestResumeChild_ARunMadeByForkTakesItsChildAlong resumes a fork whose child failed in the run that it was forked from.
func TestResumeChild_ARunMadeByForkTakesItsChildAlong(t *testing.T) {
	t.Parallel()

	for name, end := range staleEnds {
		for route, given := range map[string]struct{ changed, refused bool }{
			"the file did not change": {},
			"the file changed":        {changed: true},
			"after a refused resume":  {changed: true, refused: true},
		} {
			t.Run(name+", "+route, func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()
					resumeFork(t, base, end, given.changed, given.refused)
				})
			})
		}
	}
}

// TestResumeChild_AChildThatIsBeingRefusedRunsAgain has a stale read: the resume reads the child as running, and the store holds its refusal.
func TestResumeChild_AChildThatIsBeingRefusedRunsAgain(t *testing.T) {
	t.Parallel()

	for name, end := range staleEnds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				flow := bodyFlow(fmt.Sprintf(staleFan, "done", `"21"`, "w", "")+end) + staleWorker
				rig := newStaleRig(t, base, flow, map[string]int{"21": 1, testItem: 1})
				rig.write(t)
				rig.refused(t, childOne)
				require.NoError(t, os.WriteFile(rig.file, []byte(flow), 0o600))

				store := rig.client.flow
				rig.client.flow = (&forkFault{list: func(rows []dbos.WorkflowStatus, err error) ([]dbos.WorkflowStatus, error) {
					for i := range rows {
						if rows[i].ID == childOne {
							rows[i].Status = dbos.WorkflowStatusPending
						}
					}

					return rows, err
				}}).over(store)
				require.NoError(t, rig.client.Resume(testItem))

				rig.client.flow = store

				require.NoError(t, rig.ends(t, testRun), "the run")
				require.NoError(t, rig.ends(t, childOne), "the child")
				require.Equal(t, 2, rig.childStarts("21", 1))
			})
		})
	}
}

// TestResumeChild_APlainResumeAfterALateRefusalTakesNoOldEnd has a child that fails on the old file after the plain resume.
func TestResumeChild_APlainResumeAfterALateRefusalTakesNoOldEnd(t *testing.T) {
	t.Parallel()

	for name, canceled := range map[string]bool{"it still runs": false, "the user canceled it": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newHeldRig(t, base, "21")
				store := rig.client.flow
				rig.client.flow = (&forkFault{list: hidesOnce(childOne)}).over(store)
				require.ErrorContains(t, rig.client.ResumeOnThisFile(testItem), rig.refusal())

				rig.client.flow = store

				if canceled {
					require.NoError(t, rig.client.Cancel("21"))
				}

				require.NoError(t, rig.client.Resume(testItem))
				close(rig.free)

				err := rig.ends(t, testRun)

				if canceled {
					require.Error(t, err)
					require.Equal(t, dbos.WorkflowStatusCancelled, rig.status(t, childOne))

					return
				}

				require.NoError(t, err)
				rig.onNewFile(t, "21")
			})
		})
	}
}

// TestResumeChild_AResumeThatStopsBeforeTheRunLosesNothing has a store that refuses the rewind of the run, which is the only run that a resume writes.
func TestResumeChild_AResumeThatStopsBeforeTheRunLosesNothing(t *testing.T) {
	t.Parallel()

	for name, end := range staleEnds {
		for _, changed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, changed file %v", name, changed), func(t *testing.T) {
				t.Parallel()
				eachStore(t, func(t *testing.T, base *agentRig) {
					t.Helper()

					flow := bodyFlow(fmt.Sprintf(staleFan, "done", `"21"`, "w", "")+end) + staleWorker
					rig := newStaleRig(t, base, flow, map[string]int{"21": 1, testItem: 1})
					resume := rig.client.Resume

					if changed {
						rig.write(t)

						resume = rig.client.ResumeOnThisFile
					}

					require.Empty(t, stopAt(t, rig.client, 0, func() error { return resume(testItem) }))
					require.Equal(t, 1, rig.childStarts("21", 1), "no child runs before the run")
					require.NoError(t, resume(testItem))
					require.NoError(t, rig.ends(t, testRun))
					require.Equal(t, 2, rig.childStarts("21", 1), "the child ran again once")
				})
			})
		}
	}
}

// TestResumeChild_TheRefusalNamesACommandThatWorks runs the cancel that the text names, on the build that started the child.
func TestResumeChild_TheRefusalNamesACommandThatWorks(t *testing.T) {
	t.Parallel()

	for name, other := range map[string]bool{"a child of this build": false, "a child of another build": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachStore(t, func(t *testing.T, base *agentRig) {
				t.Helper()

				rig := newHeldRig(t, base, "21")
				move := rig.client.ResumeOnThisFile

				if other {
					move = rig.h.client(t, otherBuild).ResumeOnThisBuildAndFile
				}

				require.ErrorContains(t, move(testItem), rig.refusal())

				canceled := rig.client.Cancel("21")
				close(rig.free)
				require.Error(t, rig.ends(t, childOne))
				require.NoError(t, canceled, "the cancel that the text names")
				require.NoError(t, move(testItem))
			})
		})
	}
}
