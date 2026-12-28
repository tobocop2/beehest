package flow

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
)

// stillWaits is the result of a merge or of a read that leaves the checks of a ready pull request without a verdict.
var stillWaits = merge.Result{Stop: merge.Refused, Reason: merge.Readied}

// readiedRig is a rig whose pull request of item 1 is a draft that the first merge call marks ready. awaits are the answers of the reads of its checks.
func readiedRig(t *testing.T, awaits ...merge.Result) *handRig {
	t.Helper()

	rig := newHandRig(t)
	rig.script("1", rig.view("1", "OPEN", false))
	rig.host.drafts = map[string]bool{"1": true}
	rig.merger.script["1"] = []merge.Result{stillWaits}
	rig.merger.awaits = awaits

	return rig
}

// waitSteps are the steps of the wait of item 1 that the run recorded.
func waitSteps(t *testing.T, engine *Engine) []string {
	t.Helper()

	return slices.DeleteFunc(stepNames(t, engine), func(name string) bool {
		return !strings.HasPrefix(name, "merge:b.checks#") && !strings.HasPrefix(name, "merge:b.again#") && !strings.HasPrefix(name, "merge:b.redraft#")
	})
}

func TestReadiedMerge_ADraftMergesOnlyAfterTheChecksOfTheReadyPullRequest(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t, stillWaits, merge.Result{Stop: merge.Done})
	engine := rig.engine(t)
	body := strings.Replace(rig.call("1", ""), "closes = []", "closes = [], own_draft = 9", 1)

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(body)), modeOff())

	require.NoError(t, err)
	assert.Equal(t, "report 1  ", rig.reportLine(t))
	assert.Equal(t, []string{"merge:b.checks#1@1", "merge:b.checks#1@2", "merge:b.checks#1@3", "merge:b.again#1"}, waitSteps(t, engine))
	require.Len(t, rig.merger.given, 2, "one call marks the draft ready and one merges")
	assert.True(t, rig.merger.given[0].Intent.Draft)
	assert.Equal(t, 9, rig.merger.given[0].OwnDraft, "the first call may mark the draft of the run ready")
	assert.False(t, rig.merger.given[1].Intent.Draft, "the second intent is the one of a ready pull request")
	assert.Zero(t, rig.merger.given[1].OwnDraft, "the second call marks nothing ready")
	assert.Empty(t, rig.host.pr.marked(), "a merged pull request is not put back to draft")
}

// The forge lists a job that needs another one only when that one ends, so one read can find every listed check passed while CI goes on.
func TestReadiedMerge_APassThatTheNextReadDoesNotFindMergesNothingYet(t *testing.T) {
	t.Parallel()

	pass := merge.Result{Stop: merge.Done}

	for name, one := range map[string]struct {
		awaits []merge.Result
		reads  int
		merges int
	}{
		"the last job runs and passes": {[]merge.Result{pass, stillWaits, pass, pass}, 4, 2},
		"the last job fails":           {[]merge.Result{pass, {Stop: merge.Refused, Refusal: []string{"REFUSE: checks are not green"}}}, 2, 1},
	} {
		rig := readiedRig(t, one.awaits...)

		_, err := rig.walk(t, rig.call("1", ""))

		require.NoError(t, err, name)
		assert.Len(t, rig.merger.stages, one.reads, name)
		assert.Len(t, rig.merger.given, one.merges, name)
	}
}

func TestReadiedMerge_ARefusalAfterTheMarkPutsThePullRequestBackToDraft(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t, merge.Result{Stop: merge.Refused, Refusal: []string{"REFUSE: CI did not run"}})

	_, err := rig.walk(t, rig.call("1", ""))

	require.NoError(t, err)
	assert.Contains(t, rig.reportLine(t), "1:REFUSE: CI did not run")
	assert.Len(t, rig.merger.given, 1, "nothing is merged")
	assert.Equal(t, []string{"1:true"}, rig.host.pr.marked())
}

func TestReadiedMerge_ACallThatMarksTheDraftReadyAndThenRefusesPutsItBackToDraft(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t)
	rig.merger.script["1"] = []merge.Result{{Stop: merge.Refused, Reason: merge.Transient, Refusal: []string{"REFUSE: cannot read #1 again"}}}

	_, err := rig.walk(t, rig.call("1", ""))

	require.NoError(t, err)
	assert.Contains(t, rig.reportLine(t), "1:REFUSE: cannot read #1 again")
	assert.Empty(t, rig.merger.stages, "there is no wait")
	assert.Equal(t, []string{"1:true"}, rig.host.pr.marked())
}

func TestReadiedMerge_ADraftThatNoCallMarkedReadyIsNotTouched(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t)
	rig.script("1", rig.view("1", "OPEN", true))
	rig.merger.script["1"] = []merge.Result{{Stop: merge.Refused, Refusal: []string{"REFUSE: #1 is a draft"}}}

	_, err := rig.walk(t, rig.call("1", ""))

	require.NoError(t, err)
	assert.Contains(t, rig.reportLine(t), "1:REFUSE: #1 is a draft")
	assert.Empty(t, rig.merger.stages, "there is no wait")
	assert.Empty(t, rig.host.pr.marked())
}

func TestReadiedMerge_ABaseThatMovedInTheWaitDefersTheMemberAndMergesNothing(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t, merge.Result{Stop: merge.Done})
	body := rig.call("1", "")
	rig.merger.onAwait = func() { rig.repo.must(t, "update-ref", "refs/heads/main", rig.heads["3"]) }

	_, err := rig.walk(t, body)

	require.NoError(t, err)
	assert.Contains(t, rig.reportLine(t), "1:"+reasonMoved)
	assert.Len(t, rig.merger.given, 1)
	assert.Equal(t, []string{"1:true"}, rig.host.pr.marked())
}

func TestReadiedMerge_TheWaitHasALimit(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t, stillWaits)

	_, err := rig.walk(t, rig.call("1", ""))

	require.ErrorIs(t, err, errMergeRefused)
	require.ErrorContains(t, err, "had no verdict at the last read")
	require.Len(t, rig.merger.stages, readiedReads+1)
	assert.Equal(t, merge.StageStart, rig.merger.stages[startReads-2])
	assert.Equal(t, merge.StageRun, rig.merger.stages[startReads-1])
	assert.Equal(t, merge.StageLast, rig.merger.stages[readiedReads-1])
	assert.Len(t, rig.merger.given, 1, "nothing is merged")
	assert.Equal(t, []string{"1:true"}, rig.host.pr.marked())
}

func TestReadiedMerge_ChecksThatCannotBeReadInTheWaitMergeNothingAndNameTheRead(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t)
	ready := shipPull(t, rig.heads["1"], map[string]any{"baseRefName": "main", "headRefName": "1"})
	world := &landWorld{shipWorld: &shipWorld{pull: ready, checksErr: errors.New("the forge gave no checks")}, repo: rig.repo}
	forge := &forgeMerger{worlds: map[string]*landWorld{"1": world}, lines: map[string][]string{}}
	rig.merger.over = forge.Await

	_, err := rig.walk(t, rig.call("1", ""))

	require.NoError(t, err)
	assert.Contains(t, rig.reportLine(t), fmt.Sprintf("1:REFUSE: cannot read the checks for #%d", testPull))
	assert.Contains(t, forge.said("1"), "the forge gave no checks", "the run record holds the answer of the forge")
	assert.Len(t, rig.merger.stages, readiedReads, "the wait reads until its last read")
	assert.Len(t, rig.merger.given, 1, "nothing is merged")
	assert.Equal(t, "README", rig.mainFiles(t))
	assert.Equal(t, []string{"1:true"}, rig.host.pr.marked())
}

func TestReadiedMerge_AMergeThatFailsPutsThePullRequestBackToDraft(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t)
	rig.merger.script, rig.merger.err = nil, errFake

	_, err := rig.walk(t, rig.call("1", ""))

	require.ErrorContains(t, err, errFake.Error())
	assert.Equal(t, []string{"1:true"}, rig.host.pr.marked())
}

func TestReadiedMerge_ACancelInTheWaitPutsThePullRequestBackToDraft(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t, stillWaits)
	rig.h.sleep = 2 * time.Second
	rig.h.flowIs(t, bodyFlow(rig.call("1", "")))

	engine := rig.engine(t)
	client := rig.h.client(t, testVersion)
	run := runInBackground(engine, testItem)

	waitOn(t, inASleep(t, engine))
	require.NoError(t, client.Cancel(testItem))
	rig.h.tick(t)

	require.Error(t, receive(t, run).err)
	assert.Equal(t, []string{"1:true"}, rig.host.pr.marked())
	assert.Len(t, rig.merger.given, 1, "nothing is merged")
}

func TestReadiedMerge_AStopOfTheEngineInTheWaitGoesOnWithNoSecondMark(t *testing.T) {
	t.Parallel()

	rig := readiedRig(t, stillWaits, merge.Result{Stop: merge.Done})
	rig.h.sleep = 2 * time.Second
	rig.h.flowIs(t, bodyFlow(rig.call("1", "")))

	first, err := NewEngine(t.Context(), rig.h.opts, rig.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	run := runInBackground(first, testItem)

	waitOn(t, inASleep(t, first))
	require.NoError(t, first.Shutdown(t.Context()))
	require.Error(t, receive(t, run).err)
	assert.Empty(t, rig.host.pr.marked(), "a stop of the engine leaves the pull request ready")

	rig.h.sleep = time.Millisecond
	second := rig.engine(t)

	handle, err := dbos.RetrieveWorkflow[ItemResult](second.ctx, testRun)
	require.NoError(t, err)

	_, err = resultOfHandle(t, second.ctx, handle)

	require.NoError(t, err)
	assert.Len(t, rig.merger.given, 2, "one call marked the draft ready before the stop, and one merged after it")
	assert.Equal(t, []string{"merge:b.checks#1@1", "merge:b.checks#1@2", "merge:b.checks#1@3", "merge:b.again#1"}, waitSteps(t, second))
}
