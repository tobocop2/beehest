package flow

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// The heads of the pushes of these tests. A push that a fork may replace names a full commit id.
var (
	headA = strings.Repeat("a", 40)
	headB = strings.Repeat("b", 40)
	headC = strings.Repeat("c", 40)
	headD = strings.Repeat("d", 40)
)

var errRejected = errors.New("rejected: non-fast-forward")

// leaseForge is a forge whose Push follows the rules of git on a remote that holds one head for each branch. It keeps the head of each branch in heads, and
// the commits that each head holds below it in under. A push takes a head that is there already, a new branch and a fast forward, and with a lease only the
// head that the lease names. tries records the lease of each call. down fails each call, as a remote that cannot be read does.
// PushChange compares the same heads. A run made each commit that its push adds, but for the commits of theirs.
type leaseForge struct {
	*fakeForge

	mu    sync.Mutex
	heads map[string]string
	under map[string][]string
	tries []string
	down  error
	// theirs are the commits of another person.
	theirs []string
	// unlisted makes PushChange name no commit as made, so the record of the push is one of a build that recorded none.
	unlisted bool
	// afterRead, when set, runs once PushChange has read the remote.
	afterRead func()
	// protected, when set, is the error of a push whose lease names the head that is there, as a remote that takes no forced push gives it.
	protected error
}

func (f *leaseForge) Push(_ context.Context, _, _, branch, head, expect string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.tries = append(f.tries, expect)
	if f.down != nil {
		return f.down
	}

	if err := f.refusal(strings.ToLower(branch), head, expect); err != nil {
		return err
	}

	f.heads[strings.ToLower(branch)] = head

	return nil
}

// refusal is why the remote does not take head on branch with the lease expect, or nil when it takes it.
func (f *leaseForge) refusal(branch, head, expect string) error {
	at, found := f.heads[branch]

	switch {
	case at == head:
		return nil
	case expect != "" && at == expect:
		return f.protected
	case expect == "" && (!found || slices.Contains(f.under[head], at)):
		return nil
	}

	return errRejected
}

func (f *leaseForge) PushChange(_ context.Context, _, _ string, ask model.PushAsk) (model.PushChange, error) {
	if f.afterRead != nil {
		defer f.afterRead()
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	change := model.PushChange{Old: cmp.Or(ask.Expect, f.heads[strings.ToLower(ask.Branch)])}

	if !f.unlisted {
		change.Made = without(f.held(ask.Head), append(slices.Clone(f.theirs), f.onRemote()...))
	}

	kept := f.held(ask.Head)

	for _, base := range ask.Bases {
		if !strings.EqualFold(base, ask.Branch) {
			kept = append(kept, f.held(f.heads[strings.ToLower(base)])...)
		}
	}

	change.Lost = without(f.held(change.Old), kept)

	return change, f.down
}

// held are the commits that head holds, itself first. No head holds none.
func (f *leaseForge) held(head string) []string {
	if head == "" {
		return nil
	}

	return append([]string{head}, f.under[head]...)
}

// onRemote are the commits that the branches of the remote hold.
func (f *leaseForge) onRemote() []string {
	var all []string
	for _, head := range f.heads {
		all = append(all, f.held(head)...)
	}

	return all
}

// without returns the commits that are not in the others.
func without(commits, others []string) []string {
	return slices.DeleteFunc(slices.Clone(commits), func(commit string) bool { return slices.Contains(others, commit) })
}

func (f *leaseForge) at(branch string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.heads[strings.ToLower(branch)]
}

// set puts head on branch of the remote as somebody else would, and forgets the tries before it.
func (f *leaseForge) set(branch, head string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if head == "" {
		delete(f.heads, strings.ToLower(branch))
	} else {
		f.heads[strings.ToLower(branch)] = head
	}

	f.tries = nil
}

func (f *leaseForge) leases() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.tries)
}

// leasePushFlow pushes the head and the lease that the vars name to the branch that they name.
const leasePushFlow = `def main(item):
    f = facts()
    command(name = "one", run = ["one"])
    push(name = "p", branch = f.vars["branch"], head = f.vars["head"], expect = f.vars["expect"])
    command(name = "three", run = ["three"])
`

// leaseWorld is an item whose first run pushed headA to branch fix-7 of a lease remote and ended. It returns the world and the remote.
func leaseWorld(t *testing.T, change ...func(*Engine)) (*forkWorld, *leaseForge) {
	t.Helper()

	return leaseWorldOn(t, newHarness, change...)
}

// leaseWorldOn is leaseWorld on the harness that newOn makes.
func leaseWorldOn(t *testing.T, newOn func(*testing.T) *harness, change ...func(*Engine)) (*forkWorld, *leaseForge) {
	t.Helper()

	w := &forkWorld{h: newOn(t), mode: &atomic.Value{}}
	w.h.facts = func(project string) model.Project {
		return model.Project{Name: project, Repo: "o/n", BaseBranch: "main", Vars: map[string]any{"branch": "fix-7", "head": headA, "expect": ""}}
	}
	remote := &leaseForge{fakeForge: w.h.forge, heads: map[string]string{}, under: map[string][]string{}}
	w.engine = w.h.engineWith(t, func(e *Engine) {
		e.deps.Forge = remote

		for _, apply := range change {
			apply(e)
		}
	})
	w.client = w.h.client(t, testVersion)
	w.file = writeFlow(t, leasePushFlow)

	_, err := w.engine.RunFile(testItem, testProject, w.file, modeOff())
	require.NoError(t, err)
	require.Equal(t, headA, remote.at("fix-7"), "control: the first run pushed")
	remote.set("fix-7", headA)

	return w, remote
}

// runPushes starts a new run of the item that pushes head to fix-7 with the lease, and requires that it lands.
func runPushes(t *testing.T, w *forkWorld, remote *leaseForge, head, lease string) {
	t.Helper()

	w.h.facts = func(project string) model.Project {
		return model.Project{Name: project, Repo: "o/n", BaseBranch: "main", Vars: map[string]any{"branch": "fix-7", "head": head, "expect": lease}}
	}

	_, err := w.engine.RunFile(testItem, testProject, w.file, modeOff())
	require.NoError(t, err)
	require.Equal(t, head, remote.at("fix-7"), "control: the run pushed")
	remote.set("fix-7", head)
}

// forkHeadVars forks the run source from the command before the push with head and lease.
func forkHeadVars(t *testing.T, w *forkWorld, source, head, lease string, more ...func(*ForkRequest)) (string, error) {
	t.Helper()

	req := ForkRequest{Run: source, Step: "command:one#1", Vars: map[string]any{"head": head, "expect": lease}}
	for _, apply := range more {
		apply(&req)
	}

	id, err := w.client.Fork(req)
	require.NoError(t, err)

	soon(t, func() bool {
		rows, err := dbos.ListWorkflows(w.client.flow, dbos.WithFilterWorkflowIDs(id))

		return err == nil && len(rows) == 1 && (rows[0].Status == dbos.WorkflowStatusSuccess || rows[0].Status == dbos.WorkflowStatusError)
	}, "the fork ends")

	return id, w.row(t, id).Error
}

func TestForkPush_AForkMakesTheBranchThatIsNotOnTheRemote(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.set("fix-7", "")

	_, err := forkHeadVars(t, w, testRun, headB, "")

	require.NoError(t, err)
	assert.Equal(t, headB, remote.at("fix-7"))
	assert.Equal(t, []string{""}, remote.leases(), "one plain push")
}

func TestForkPush_AForkReplacesTheCommitThatAnOlderRunPushed(t *testing.T) {
	t.Parallel()

	for name, newOn := range map[string]func(*testing.T) *harness{"sqlite": newHarness, "postgres": postgresHarness} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w, remote := leaseWorldOn(t, newOn)

			_, err := forkHeadVars(t, w, testRun, headB, "")

			require.NoError(t, err)
			assert.Equal(t, headB, remote.at("fix-7"))
			assert.Equal(t, []string{"", headA}, remote.leases(), "a plain push first, then a lease on the tip that was compared")
		})
	}
}

func TestForkPush_AForkKeepsACommitOfAnotherPersonOnTopOfTheHeadOfARun(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.under[headC] = []string{headA}
	remote.set("fix-7", headC)

	id, err := forkHeadVars(t, w, testRun, headB, "")

	require.ErrorContains(t, errors.New(errorText(err)), "rejected: non-fast-forward")
	assert.Contains(t, errorText(err), "Run "+id+" is a fork: it replaces a commit on branch fix-7 only when a run of item 12 is recorded as the maker of that commit, "+
		"and none is for commit "+headC)
	assert.Contains(t, errorText(err), "To let the run push, first keep that commit on a branch with another name, "+
		"then run git push <remote> --delete fix-7. Run beehest resume 12 to continue it from its last finished step")
	assert.Equal(t, headC, remote.at("fix-7"), "the commit of the other person stays")
	assert.Equal(t, []string{""}, remote.leases(), "one plain push and no lease")
}

// Another person adds a commit to the branch, and run 2 takes it in and pushes. A fork of run 1 would take that commit away with the head of run 2.
func TestForkPush_AForkKeepsACommitOfAnotherPersonUnderTheHeadOfARun(t *testing.T) {
	t.Parallel()

	for name, lease := range map[string]string{"a_step_with_no_lease": "", "a_step_with_the_head_as_its_lease": headB} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w, remote := leaseWorld(t)
			remote.under[headC] = []string{headA}
			remote.under[headB] = []string{headC, headA}
			remote.set("fix-7", headC)
			runPushes(t, w, remote, headB, "")

			_, err := forkHeadVars(t, w, testRun, headD, lease)

			assert.Contains(t, errorText(err), "and none is for commit "+headC)
			assert.Contains(t, errorText(err), "git push <remote> --delete fix-7")
			assert.Equal(t, headB, remote.at("fix-7"), "the branch stays, and so does the commit of the other person")
			assert.NotContains(t, remote.leases(), headB, "no lease was tried")
		})
	}
}

// A run that rebases its item pushes new commits in place of the commits of an earlier run, and commits of the base come under its head.
func TestForkPush_AForkReplacesTheCommitsThatARunRebased(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.set("main", headC)
	remote.under[headB] = []string{headC}
	runPushes(t, w, remote, headB, headA)

	_, err := forkHeadVars(t, w, testRun, headD, "")

	require.NoError(t, err, "each commit that the branch loses is one that a run made, or stays on the base")
	assert.Equal(t, headD, remote.at("fix-7"))
	assert.Equal(t, []string{"", headB}, remote.leases())
}

// A run that rebases or squashes the commit of another person leaves that work in a commit of its own, and takes the first form from the branch.
func TestForkPush_AForkKeepsTheWorkOfAnotherPersonThatARunWroteAgain(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.under[headC] = []string{headA}
	remote.set("fix-7", headC)
	runPushes(t, w, remote, headB, headC)

	_, err := forkHeadVars(t, w, testRun, headD, "")

	assert.Contains(t, errorText(err), "and none is for commit "+headB, "the record of that push names no commit")
	assert.Equal(t, headB, remote.at("fix-7"))
}

// A commit of another person that the head of a run brought to the remote, as from a fetched pull request, is no commit of the run.
func TestForkPush_AForkKeepsACommitOfAnotherPersonThatARunBroughtToTheRemote(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.theirs = []string{headC}
	remote.under[headB] = []string{headC, headA}
	runPushes(t, w, remote, headB, "")

	_, err := forkHeadVars(t, w, testRun, headD, "")

	assert.Contains(t, errorText(err), "and none is for commit "+headC)
	assert.Equal(t, headB, remote.at("fix-7"))
}

// The record of a push from a build that listed no commits does not tell whose the commits are.
func TestForkPush_AForkKeepsTheBranchOfAPushWhoseRecordNamesNoCommits(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.unlisted = true
	runPushes(t, w, remote, headB, headA)

	_, err := forkHeadVars(t, w, testRun, headD, "")

	assert.Contains(t, errorText(err), "and none is for commit "+headB)
	assert.Equal(t, headB, remote.at("fix-7"))
}

// The commit reaches the branch after the fork compared it and before the fork pushes.
func TestForkPush_ACommitThatArrivesAfterTheCompareFailsTheLease(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.under[headC] = []string{headA}
	remote.afterRead = func() { remote.set("fix-7", headC) }

	_, err := forkHeadVars(t, w, testRun, headB, "")

	assert.Contains(t, errorText(err), "its push with a lease on commit "+headA+" failed: rejected: non-fast-forward")
	assert.Contains(t, errorText(err), "git push <remote> --delete fix-7")
	assert.Equal(t, headC, remote.at("fix-7"))
	assert.Equal(t, []string{"", headA}, remote.leases(), "the lease names the tip that was compared")
}

func TestForkPush_AForkNamesWhyThePushWithALeaseFailed(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)

	_, err := forkHeadVars(t, w, testRun, headB, "")
	require.NoError(t, err)

	remote.set("fix-7", headB)
	remote.protected = errors.New("protected branch hook declined")

	_, err = forkHeadVars(t, w, testRun, headC, "")

	assert.Contains(t, errorText(err), "rejected: non-fast-forward")
	assert.Contains(t, errorText(err), "its push with a lease on commit "+headB+" failed: protected branch hook declined")
	assert.Equal(t, []string{"", headB}, remote.leases())
	assert.Equal(t, headB, remote.at("fix-7"))
}

func TestForkPush_ABranchThatNoRunPushedRefusesAForkAsItRefusesARun(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.set("other", headC)

	_, err := forkHeadVars(t, w, testRun, headB, "", func(req *ForkRequest) { req.Vars["branch"] = "other" })

	assert.Contains(t, errorText(err), "rejected: non-fast-forward")
	assert.NotContains(t, errorText(err), "is a fork", "no record of the item is about this branch")
	assert.Equal(t, headC, remote.at("other"))
}

func TestForkPush_ABranchThatTwoRunsPushedIsWarnedOfOnce(t *testing.T) {
	t.Parallel()

	// A run pushed Fix-7 and two runs pushed fix-7. The remote lists the name that it holds, and only that name is found there.
	pushes := []recordedPush{{"r3", "Fix-7", headB, nil}, {"r2", "fix-7", headB, []string{headB}}, {"r1", "fix-7", headA, []string{headA}}}

	lines := branchWarnings(ItemInput{Item: "12", Project: testProject}, headC+"\trefs/heads/fix-7\n", pushes)

	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], "holds commit "+headC)
	assert.Empty(t, branchWarnings(ItemInput{Item: "12", Project: testProject}, headA+"\trefs/heads/fix-7\n", pushes), "a commit of any run of the item is no warning")

	shared := branchWarnings(ItemInput{Item: "12", Project: testProject}, headA+"\trefs/heads/fix-7\n", pushes, "Fix-7")

	require.Len(t, shared, 1)
	assert.Contains(t, shared[0], "branch fix-7 is a base branch, and a fork replaces no commit on it")
	assert.NotContains(t, shared[0], "--delete", "no command that removes a base branch")
}

func TestForkPush_AForkWhoseCommitsHoldTheCommitOfSomebodyElsePushesIt(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.under[headB] = []string{headA, headC}
	remote.set("fix-7", headC)

	_, err := forkHeadVars(t, w, testRun, headB, "")

	require.NoError(t, err)
	assert.Equal(t, headB, remote.at("fix-7"), "a fast forward loses no commit")
}

func TestForkPush_ARemoteThatCannotBeReadTakesNothing(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.down = errors.New("could not read from remote repository")

	_, err := forkHeadVars(t, w, testRun, headB, "")

	assert.Contains(t, errorText(err), "could not read from remote repository")
	assert.Equal(t, headA, remote.at("fix-7"))
	assert.Empty(t, remote.leases(), "the read failed, so no push was tried")
}

// A push that reached the remote and left no record, as after a kill, is a push of the head that is there: the replay changes nothing and passes.
func TestForkPush_AReplayOfAPushThatLeftNoRecordPasses(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	remote.set("fix-7", headB)

	_, err := forkHeadVars(t, w, testRun, headB, "")

	require.NoError(t, err)
	assert.Equal(t, headB, remote.at("fix-7"))
}

func TestForkPush_AForkReplacesTheCommitThatAForkBeforeItPushed(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)

	_, err := forkHeadVars(t, w, testRun, headB, "")
	require.NoError(t, err)
	remote.set("fix-7", headB)

	_, err = forkHeadVars(t, w, testRun, headC, "")

	require.NoError(t, err, "the source of the second fork did not push headB, and the run that did is a run of the item")
	assert.Equal(t, headC, remote.at("fix-7"))
	assert.Equal(t, []string{"", headB}, remote.leases(), "the lease is the tip, which the fork before it made")
}

func TestForkPush_ABranchThatDiffersOnlyByCaseIsTheBranchOfAnEarlierRun(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)

	_, err := forkHeadVars(t, w, testRun, headB, "", func(req *ForkRequest) { req.Vars["branch"] = "Fix-7" })

	require.NoError(t, err)
	assert.Equal(t, headB, remote.at("fix-7"))
	assert.Equal(t, []string{"", headA}, remote.leases())
}

func TestForkPush_ARunThatIsNoForkReplacesNothing(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	w.h.facts = func(project string) model.Project {
		return model.Project{Name: project, Repo: "o/n", BaseBranch: "main", Vars: map[string]any{"branch": "fix-7", "head": headB, "expect": ""}}
	}

	_, err := w.engine.RunFile(testItem, testProject, w.file, modeOff())

	require.ErrorContains(t, err, "rejected: non-fast-forward")
	assert.Equal(t, headA, remote.at("fix-7"))
	assert.Equal(t, []string{""}, remote.leases(), "a second run of an item tries no lease of its own")
}

func TestForkPush_ALeaseOfAForkReplacesOnlyACommitThatTheItemMade(t *testing.T) {
	t.Parallel()

	t.Run("a_recorded_commit_is_the_lease", func(t *testing.T) {
		t.Parallel()

		w, remote := leaseWorld(t)

		_, err := forkHeadVars(t, w, testRun, headB, headA)

		require.NoError(t, err)
		assert.Equal(t, headB, remote.at("fix-7"))
		assert.Equal(t, []string{headA}, remote.leases())
	})

	t.Run("a_commit_of_somebody_else_is_refused", func(t *testing.T) {
		t.Parallel()

		w, remote := leaseWorld(t)
		remote.set("fix-7", headC)

		id, err := forkHeadVars(t, w, testRun, headB, headC)

		assert.Contains(t, errorText(err), "Run "+id+" is a fork: it replaces a commit on branch fix-7 only when a run of item 12 is recorded as the maker of that commit, "+
			"and none is for commit "+headC)
		assert.Equal(t, headC, remote.at("fix-7"))
		assert.Empty(t, remote.leases(), "no push was tried")
	})

	t.Run("a_branch_that_no_run_pushed_takes_the_lease_of_the_step", func(t *testing.T) {
		t.Parallel()

		w, remote := leaseWorld(t)
		remote.set("other", headC)

		_, err := forkHeadVars(t, w, testRun, headB, headC, func(req *ForkRequest) { req.Vars["branch"] = "other" })

		require.NoError(t, err)
		assert.Equal(t, headB, remote.at("other"))
	})
}

// A head that git would resolve to another commit in the push repository is no proof of a push.
func TestForkPush_ARecordOfANameThatIsNoCommitIDIsNoPush(t *testing.T) {
	t.Parallel()

	records := []dbos.StepInfo{{StepName: "push#1", Output: `{"outputs":{"branch":"b1","head":"main"}}`}}

	assert.Empty(t, recordedPushes("item-12-r1", records))
}

func TestForkPush_TheRunsAreListedWithTheNewestPushFirst(t *testing.T) {
	t.Parallel()

	records := []dbos.StepInfo{
		recordOf(t, 1, "push#1", map[string]any{"branch": "b1", "head": headA}),
		{StepID: 2, StepName: "push:p#2", Output: `{"outputs":{"branch":"b1","head":"` + headB + `"},"made":["` + headB + `","` + headC + `"]}`},
	}

	pushes := recordedPushes("r1", records)

	assert.Equal(t, []recordedPush{{"r1", "b1", headB, []string{headB, headC}}, {"r1", "b1", headA, nil}}, pushes)
	assert.True(t, pushedBefore(pushes, "B1", "r2"), "a name in another case is the same branch")
	assert.False(t, pushedBefore(pushes, "b1", "r1"), "the pushes of the run itself are not before it")
	assert.Empty(t, strangerIn([]string{headC, headB}, pushes))
	assert.Equal(t, headA, strangerIn([]string{headB, headA, headD}, pushes), "a push that lists no commits proves none, and the first such commit is named")
}

func TestForkPush_AStoreThatCannotBeReadStopsThePush(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		lease string
		after int32
		want  string
	}{
		"whether the run is a fork":              {"", 0, "read the run item-12-r2"},
		"the pushes for a step with no lease":    {"", 1, "list the runs of item 12"},
		"the pushes for the lease of a step":     {headA, 1, "list the runs of item 12"},
		"the pushes of a fork with another name": {headC, 1, "list the runs of item 12"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			armed, count := &atomic.Bool{}, &atomic.Int32{}
			w, remote := leaseWorld(t, func(e *Engine) { e.ctx = &listFailsAfter{Context: e.ctx, armed: armed, after: tc.after, count: count} })
			w.h.commands.before = func(context.Context, CommandRequest) error {
				armed.Store(true)

				return nil
			}

			_, err := forkHeadVars(t, w, testRun, headB, tc.lease)

			assert.Contains(t, errorText(err), tc.want)
			assert.Equal(t, headA, remote.at("fix-7"))
		})
	}
}

// listFailsAfter is a store whose list of runs fails once armed is set and the next after lists have passed. The push step lists the runs in this order:
// whether the run is a fork, then the runs of the item, then the runs that each push reads for itself.
type listFailsAfter struct {
	dbos.Context

	armed *atomic.Bool
	count *atomic.Int32
	after int32
}

func (l *listFailsAfter) ListWorkflows(_ dbos.Client, opts ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	if l.armed.Load() && l.count.Add(1) > l.after {
		return nil, errors.New("the store failed")
	}

	return dbos.ListWorkflows(l.Context, opts...)
}

func TestForkPush_TheStepsOfARunThatCannotBeReadGiveNoPushes(t *testing.T) {
	t.Parallel()

	w, _ := leaseWorld(t)
	store := w.client.store()
	store.flow = (&forkFault{steps: errors.New("no steps")}).over(store.flow)

	_, err := pushesOf(store, testProject, testItem)

	require.ErrorContains(t, err, "read the steps of item-12-r1: no steps")
}

func TestForkPush_ARunWhoseProjectCannotBeReadGivesNoPushes(t *testing.T) {
	t.Parallel()

	w, _ := leaseWorld(t)
	store := w.client.store()
	store.flow = (&forkFault{list: func(rows []dbos.WorkflowStatus, err error) ([]dbos.WorkflowStatus, error) {
		for i := range rows {
			rows[i].Input = "no input"
		}

		return rows, err
	}}).over(store.flow)

	_, err := pushesOf(store, testProject, testItem)

	require.ErrorContains(t, err, "read the project of item-12-r1")
}

// Two projects can each have an item with one id, and share a remote. A fork of the run of one project replaces no commit that the other pushed.
func TestForkPush_AForkReplacesNoCommitThatAnotherProjectPushed(t *testing.T) {
	t.Parallel()

	w, remote := leaseWorld(t)
	w.h.facts = func(project string) model.Project {
		return model.Project{Name: project, Repo: "o/n", BaseBranch: "main", Vars: map[string]any{"branch": "theirs", "head": headC, "expect": ""}}
	}

	_, err := w.engine.RunFile(testItem, "other", w.file, modeOff())
	require.NoError(t, err)

	pushes, err := pushesOf(w.client.store(), "other", testItem)
	require.NoError(t, err)
	require.Equal(t, []recordedPush{{"item-12-r2", "theirs", headC, []string{headC}}}, pushes, "the other project sees its own push only")

	remote.set("fix-7", headA)

	_, err = forkHeadVars(t, w, "item-12-r2", headB, "", func(req *ForkRequest) { req.Vars["branch"] = "fix-7" })

	assert.Contains(t, errorText(err), "rejected: non-fast-forward")
	assert.Equal(t, headA, remote.at("fix-7"), "the commit of the other project stays")
	assert.Equal(t, []string{""}, remote.leases(), "no lease was tried")
}

// A fork replaces no commit on the base branch of the project, also one that a run of its item pushed there.
func TestForkPush_AForkReplacesNoCommitOnTheBaseBranch(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ branch, lease, want string }{
		"a plain push":           {"main", "", "is a fork, and main is a base branch: a fork replaces no commit on it"},
		"a name in another case": {"Main", "", "is a fork, and Main is a base branch"},
		"the lease of the step":  {"main", headB, "is a fork, and main is a base branch, so the fork replaces no commit on it"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w, remote := leaseWorld(t)
			onMain := func(req *ForkRequest) { req.Vars["branch"] = tc.branch }

			_, err := forkHeadVars(t, w, testRun, headB, "", onMain)
			require.NoError(t, err, "control: a new branch and a fast forward pass")
			remote.set("main", headB)

			_, err = forkHeadVars(t, w, testRun, headC, tc.lease, onMain)

			assert.Contains(t, errorText(err), tc.want)
			assert.Equal(t, headB, remote.at("main"))
			assert.NotContains(t, remote.leases(), headB, "no lease was tried")
		})
	}
}

// The base of an item, such as an integration branch, takes no lease either.
func TestForkPush_AForkReplacesNoCommitOnTheBaseOfItsItem(t *testing.T) {
	t.Parallel()

	w, _ := leaseWorld(t)
	_, err := forkHeadVars(t, w, testRun, headB, "", func(req *ForkRequest) { req.Vars["branch"] = "integration/s1" })
	require.NoError(t, err)

	s := &script{e: w.engine, in: ItemInput{Item: testItem, Project: testProject, Base: "integration/s1"}}

	var tries []string

	pushes, err := pushesOf(w.client.store(), testProject, testItem)
	require.NoError(t, err)

	err = s.forkReplace(headPush{run: "item-12-r9", branch: "integration/s1", change: model.PushChange{Old: headB, Lost: []string{headB}}, pushes: pushes, write: func(lease string) error {
		tries = append(tries, lease)

		return errRejected
	}})

	require.ErrorContains(t, err, "integration/s1 is a base branch")
	assert.Equal(t, []string{""}, tries, "one plain push and no lease")
}

// remoteListing is the trees of a client whose remote lists the branches of heads. err fails the read.
type remoteListing struct {
	*fakeTrees

	heads string
	err   error
}

// RemoteHeads is the read of a caller that holds no lock of the clone. Heads, which needs that lock, stays the one of the fake.
func (r remoteListing) RemoteHeads(context.Context, string) (string, error) { return r.heads, r.err }

func TestForkPush_TheForkWarnsBeforeItMakesARunWhenItCannotPush(t *testing.T) {
	t.Parallel()

	line := func(sha, branch string) string { return sha + "\trefs/heads/" + branch + "\n" }

	for name, tc := range map[string]struct {
		heads string
		err   error
		base  string
		want  []string
	}{
		"the_branch_holds_what_the_run_pushed": {heads: line(headA, "fix-7")},
		"the_branch_is_not_there":              {heads: line(headC, "other")},
		"the_branch_is_the_base_branch": {base: "fix-7", heads: line(headA, "fix-7"), want: []string{
			"branch fix-7 is a base branch, and a fork replaces no commit on it: the new run can push it only when its own commits hold commit " + headA,
		}},
		"the_branch_holds_another_commit": {heads: line(headC, "fix-7"), want: []string{
			"branch fix-7 holds commit " + headC + ", and no run of item 12 is recorded as its maker",
			"git push <remote> --delete fix-7, then run beehest run 12 " + testProject,
		}},
		"the_remote_cannot_be_read": {err: errors.New("no route"), want: []string{"cannot tell whether the new run can push the branches of item 12: no route"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w, _ := leaseWorld(t)
			w.client.give.Trees = remoteListing{fakeTrees: w.h.trees, heads: tc.heads, err: tc.err}
			if tc.base != "" {
				w.client.give.BaseBranch = func(string) string { return tc.base }
			}

			var (
				warned []string
				made   int
			)

			_, err := forkHeadVars(t, w, testRun, headB, "", func(req *ForkRequest) {
				req.Warn = func(text string) {
					rows, listErr := dbos.ListWorkflows(w.client.flow, dbos.WithFilterWorkflowIDs("item-12-r2"))
					require.NoError(t, listErr)

					made += len(rows)
					warned = append(warned, text)
				}
			})
			require.NoError(t, err, "a warning does not refuse the fork")

			assert.Zero(t, made, "the warning comes before the run is made")

			if tc.want == nil {
				assert.Empty(t, warned)

				return
			}

			require.Len(t, warned, 1)

			for _, want := range tc.want {
				assert.Contains(t, warned[0], want)
			}
		})
	}
}

func TestForkPush_AForkThatIsRefusedWarnsOfNoBranch(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		step    string
		version string
		refusal string
	}{
		"a_run_of_another_version": {step: "command:one#1", version: "another", refusal: errStranded.Error()},
		"a_step_that_is_not_there": {step: "command:none#1", version: testVersion, refusal: `has no step "command:none#1"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w, _ := leaseWorld(t)
			w.client.give.Trees = remoteListing{fakeTrees: w.h.trees, heads: headC + "\trefs/heads/fix-7\n"}

			var warned []string

			req := ForkRequest{Run: testRun, Step: "command:one#1", Warn: func(text string) { warned = append(warned, text) }}
			w.client.warnOfBranches(req)
			require.Len(t, warned, 1, "control: the branch holds a commit of another person")

			if tc.version != testVersion {
				w.client.version = tc.version
			}

			warned, req.Step = nil, tc.step
			_, err := w.client.Fork(req)

			require.ErrorContains(t, err, tc.refusal)
			assert.Empty(t, warned, "the user must not free a branch for a fork that cannot be made")
		})
	}
}

func TestForkPush_AForkOfARunThatPushedNothingOrOfAProjectWithNoRepositoryWarnsOfNothing(t *testing.T) {
	t.Parallel()

	warned := 0
	warn := func(string) { warned++ }

	seed := forkSeed(t)
	seed.client.give.Trees = remoteListing{fakeTrees: seed.h.trees, err: errors.New("no route")}
	seed.client.warnOfBranches(ForkRequest{Run: testRun, Step: "command:two#2", Warn: warn})

	w, _ := leaseWorld(t)
	w.client.give.Trees = remoteListing{fakeTrees: w.h.trees, err: errors.New("no route")}
	w.client.warnOfBranches(ForkRequest{Run: "item-99-r1", Step: "command:one#1", Warn: warn})
	w.client.give.Repository = func(string) bool { return false }
	w.client.warnOfBranches(ForkRequest{Run: testRun, Step: "command:one#1", Warn: warn})

	// A client with no working trees cannot read a remote.
	w.client.give.Repository = nil
	w.client.give.Trees = nil
	w.client.warnOfBranches(ForkRequest{Run: testRun, Step: "command:one#1", Warn: warn})

	assert.Zero(t, warned)
}
