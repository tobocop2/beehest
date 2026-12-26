package merge_test

import (
	"context"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// handOver runs the hand-over of the request on the world.
func (w *world) handOver(req merge.Request) merge.Result {
	return merge.HandOver(context.Background(), w, req)
}

// draftWorld is a draft that every guard passes. The reads after the first one find it ready.
func draftWorld(t *testing.T, over map[string]any) *world {
	t.Helper()

	first := map[string]any{"isDraft": true}
	later := map[string]any{}

	for key, value := range over {
		first[key], later[key] = value, value
	}

	w := newWorld(t).set(t, first)
	again := pullJSON(t, later)
	w.later = &again

	return w
}

// plainForge is the world with no optional read: it cannot compare commits.
type plainForge struct{ merge.Forge }

// guardCase breaks the one fact that a guard reads. says is a text of its refusal.
type guardCase struct {
	over map[string]any
	set  func(*world, *merge.Request)
	// plain hides the optional reads of the forge.
	plain bool
	says  string
}

// guardCases has one case for each guard of the table.
func guardCases() map[string]guardCase {
	return map[string]guardCase{
		"own work":        {set: func(_ *world, r *merge.Request) { r.OwnEmails = nil }, says: "the owner logins and the owner addresses must both be set"},
		"settings":        {set: func(_ *world, r *merge.Request) { r.Repo = "" }, says: "the repository of the merge is not set"},
		"pin":             {set: func(_ *world, r *merge.Request) { r.Gated = "abc" }, says: "must be the full 40 characters"},
		"base protection": {set: func(_ *world, r *merge.Request) { r.Credentialed, r.ForgeName = true, "f" }, says: "REFUSE"},
		"alerts":          {set: func(_ *world, r *merge.Request) { r.Alerts = true }, says: "security alerts"},
		"base tip":        {set: func(w *world, _ *merge.Request) { w.fails["BranchRef"] = true }, says: "cannot read the tip of main"},
		"intent": {
			over: map[string]any{"state": "MERGED"},
			set: func(_ *world, r *merge.Request) {
				r.Intent = &merge.Intent{PR: 6, Head: sha, Base: "main", State: "OPEN"}
			},
			says: "the intent is for #6",
		},
		"state":          {over: map[string]any{"state": "CLOSED"}, says: "state is CLOSED"},
		"hold label":     {over: map[string]any{"labels": []any{map[string]any{"name": "hold"}}}, set: func(_ *world, r *merge.Request) { r.Hold = "hold" }, says: "has the label hold"},
		"closing issues": {set: func(w *world, _ *merge.Request) { w.closingRefs.Issues = []int{12} }, says: "closes #12"},
		"children":       {set: func(w *world, _ *merge.Request) { w.fails["PRList"] = true }, says: "to check for stacked children"},
		"checks":         {set: func(w *world, _ *merge.Request) { w.checks = rows(model.CheckFail) }, says: "checks are not green"},
		"file list":      {set: func(w *world, _ *merge.Request) { w.counts = &counts{commits: 1, files: 9} }, says: "the list of changed files is incomplete"},
		"CI files": {
			over: map[string]any{"files": []any{map[string]any{"path": ".github/workflows/ci.yml"}}},
			set:  func(w *world, _ *merge.Request) { w.ci = model.CIWriteNo }, says: ".github/workflows/",
		},
		"reviews": {set: func(w *world, _ *merge.Request) { w.requests = []model.ChangeRequest{{Login: "rev", Commit: sha}} }, says: "changes requested"},
		"reviewed commit": {
			set: func(w *world, _ *merge.Request) {
				w.reviews = []model.Review{{State: model.ReviewApproved, CommitID: moved}}
			},
			says: "was approved " + moved,
		},
		"proof of landing": {plain: true, says: "cannot compare commits"},
		"forbidden text":   {over: map[string]any{"body": "Generated with [Claude Code]"}, says: "forbidden text on #5"},
		"linked authors":   {over: map[string]any{"commits": []any{commitJSON("x@x", "", "fix", "")}}, says: "no linked account"},
		"commit addresses": {
			over: map[string]any{"commits": []any{commitJSON("old@x", dev, "fix", "")}},
			set: func(w *world, r *merge.Request) {
				w.committers = []model.Committer{{Login: dev, Email: meMail}}
				r.OwnLogins, r.Answered = []string{dev}, []string{"ann"}
			},
			says: "carry an address other than me@x",
		},
		"draft": {says: "#5 is a draft"},
	}
}

// TestGuards_EachGuardRefusesForTheLandersOfItsScope breaks one fact for each guard. A guard with no case here fails the test, so a new guard states what a hand-over does with it.
func TestGuards_EachGuardRefusesForTheLandersOfItsScope(t *testing.T) {
	t.Parallel()

	names, handsOver := merge.GuardNames()
	cases := guardCases()

	require.Len(t, cases, len(names), "one case for each guard")

	for _, name := range names {
		one, found := cases[name]
		require.True(t, found, "the guard %q has no case", name)

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			judge := func(land func(context.Context, merge.Forge, merge.Request) merge.Result) (merge.Result, []string) {
				w, req := draftWorld(t, one.over), request()
				if one.set != nil {
					one.set(w, &req)
				}

				var forge merge.Forge = w
				if one.plain {
					forge = plainForge{w}
				}

				return land(context.Background(), forge, req), w.writes
			}

			merged, writes := judge(merge.Run)

			assert.NotEqual(t, merge.Done, merged.Stop)
			assert.Contains(t, all(merged), one.says)
			assert.Empty(t, writes, "the merge stops before any write")

			handed, writes := judge(merge.HandOver)

			if handsOver[name] {
				assert.NotEqual(t, merge.Done, handed.Stop)
				assert.Contains(t, all(handed), one.says)
				assert.Empty(t, writes, "a refused hand-over marks nothing ready")

				return
			}

			assert.NotContains(t, all(handed), one.says, "a hand-over does not run the guard")
		})
	}
}

func TestGuards_TheHandOverLeavesOutOnlyTheGuardsOnTheMergeCall(t *testing.T) {
	t.Parallel()

	names, handsOver := merge.GuardNames()

	var left []string

	for _, name := range names {
		if !handsOver[name] {
			left = append(left, name)
		}
	}

	assert.Equal(t, []string{"base protection", "base tip", "intent", "file list", "CI files", "proof of landing", "draft"}, left)
	assert.Empty(t, merge.UnstatedGuards(), "each guard states its scope")
}

func TestHandOver_ACleanDraftIsMarkedReadyAndNothingIsMerged(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, nil)
	result := w.handOver(request())

	assert.Equal(t, merge.Done, result.Stop, all(result))
	assert.Equal(t, []string{"SetDraft 5 false"}, w.writes)
	assert.Empty(t, result.Notes)
	assert.Empty(t, result.Refusal)
	assert.False(t, w.called("BranchRef"), "the tip of the base is a fact of the merge call")
}

func TestHandOver_APullRequestThatIsReadyPassesTheGuardsWithNoWrite(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	assert.Equal(t, merge.Done, w.handOver(request()).Stop)
	assert.Empty(t, w.writes)

	w = newWorld(t)
	w.checks = rows(model.CheckFail)

	assert.Equal(t, merge.Refused, w.handOver(request()).Stop, "a ready pull request is judged like a draft")
}

func TestHandOver_WorkOfOursNeedsNoApproval(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, map[string]any{"author": map[string]any{"login": me}, "commits": []any{commitJSON(meMail, me, "fix", "")}})
	w.committers = []model.Committer{{Login: me, Email: meMail}}

	assert.Equal(t, merge.Done, w.handOver(request()).Stop, "the owner merges, and that is the approval")
	assert.Equal(t, []string{"SetDraft 5 false"}, w.writes)
}

func TestHandOver_AFailedReadOfTheFirstFactsMarksNothingReady(t *testing.T) {
	t.Parallel()

	for _, read := range []string{"PRView", "PullCounts", "Committers"} {
		w := draftWorld(t, nil)
		w.fails[read] = true
		result := w.handOver(request())

		assert.NotEqual(t, merge.Done, result.Stop, read)
		assert.Empty(t, w.writes, read)
	}
}

func TestHandOver_NoPassedCheckIsANoteAndARunningOneDefers(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, nil)
	w.checks = nil
	result := w.handOver(request())

	const note = "no check passed on #5 (0 reported). CI did not run on this head."

	assert.Equal(t, merge.Done, result.Stop, all(result))
	assert.Equal(t, []string{note}, result.Notes)
	assert.Contains(t, result.Lines, "note: "+note)

	w = draftWorld(t, nil)
	w.checks = rows(model.CheckPass, model.CheckPending)
	result = w.handOver(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.Transient, result.Reason)
	assert.Empty(t, w.writes)
}

func TestHandOver_AnOpenChildIsANoteThatNamesIt(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, nil)
	w.children = []model.PullRequest{pullJSON(t, map[string]any{"number": 7, "baseRefName": "feat"})}
	result := w.handOver(request())

	assert.Equal(t, merge.Done, result.Stop, all(result))
	assert.Equal(t, []string{"open pull requests on the branch of #5: #7. After the merge, check that the forge moved each one onto main, or retarget it."}, result.Notes)
	assert.Equal(t, []string{"SetDraft 5 false"}, w.writes)
}

func TestHandOver_ANoteThatMatchesTheForbiddenTextIsLeftOut(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, nil)
	w.checks = nil
	req := request()
	req.ForbidText = []*regexp.Regexp{regexp.MustCompile("CI did not run")}
	result := w.handOver(req)

	assert.Equal(t, merge.Done, result.Stop, all(result))
	assert.NotEmpty(t, result.Notes)
	assert.NotContains(t, result.Notes[0], "CI did not run")
	assert.NotContains(t, all(result), "CI did not run")
}

func TestHandOver_AHeadThatMovesAfterTheGuardsIsNotMarkedReady(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, nil)
	later := pullJSON(t, map[string]any{"isDraft": true, "headRefOid": moved})
	w.later = &later
	result := w.handOver(request())

	assert.Equal(t, "REFUSE: head moved to "+moved+" before #5 was marked ready. Re-gate.", last(result))
	assert.Equal(t, merge.Plain, result.Reason)
	assert.Empty(t, w.writes)
}

func TestHandOver_AReadyMarkThatFailsIsTransient(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, nil)
	w.fails["SetDraft"] = true
	result := w.handOver(request())

	assert.Equal(t, merge.Transient, result.Reason)
	assert.Equal(t, []string{"REFUSE: cannot mark #5 ready"}, result.Refusal)
}

func TestHandOver_ALaneOfCIOnceHonoursEveryCheckThatIsNotOfActions(t *testing.T) {
	t.Parallel()

	req := request()
	req.LaneOfCIOnce = true

	clean := draftWorld(t, nil)
	clean.checks = actionsRows()
	result := clean.handOver(req)

	assert.Equal(t, merge.Done, result.Stop)
	assert.Empty(t, result.Notes, "the canceled runs are the design of the setting and no warning")

	red := draftWorld(t, nil)
	red.checks = append(actionsRows(), model.Check{Name: "ci/external", Bucket: "fail"})

	assert.Equal(t, merge.Refused, red.handOver(req).Stop)
	assert.Empty(t, red.writes)

	unread := draftWorld(t, nil)
	unread.fails["PRChecks"] = true

	assert.Equal(t, merge.Refused, unread.handOver(req).Stop)
	assert.Empty(t, unread.writes)
}

func TestHandOver_AReadyMarkThatNeedsAPermissionIsAPlainRefusalThatNamesIt(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, nil)
	w.fails["SetDraft"], w.down = true, model.ErrNoPermission
	result := w.handOver(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, merge.Plain, result.Reason, "the same mark fails until the owner grants the permission")
	require.Len(t, result.Refusal, 2)
	assert.Contains(t, result.Refusal[0], "cannot mark #5 ready: the account that writes for beehest has no permission")
	assert.Contains(t, result.Refusal[1], "Give the account write access to pull requests")
}

// TestGuards_AFactThatTheForgeCannotGiveIsAPlainRefusalThatNamesIt fails each read of the first facts with a missing ability, for both landers.
func TestGuards_AFactThatTheForgeCannotGiveIsAPlainRefusalThatNamesIt(t *testing.T) {
	t.Parallel()

	for _, read := range []string{"PRView", "PullRead", "PullCounts", "Committers"} {
		for name, land := range map[string]func(context.Context, merge.Forge, merge.Request) merge.Result{"merge": merge.Run, "hand-over": merge.HandOver} {
			w := draftWorld(t, nil)
			w.fails[read], w.down = true, &model.MissingAbility{Ability: "the commits", Reason: "text of the forge"}
			result := land(context.Background(), w, request())

			assert.NotEqual(t, merge.Done, result.Stop, "%s, %s", read, name)
			assert.Equal(t, merge.Plain, result.Reason, "%s, %s", read, name)
			assert.Contains(t, result.Refusal, "        The forge cannot give what this guard needs: the commits.", "%s, %s", read, name)
			assert.NotContains(t, result.Refusal, "text of the forge")
			assert.Empty(t, w.writes)
		}
	}
}

// TestReason_AReadThatFailsIsTransientAndAMissingCapabilityIsPlain fails each read that a guard makes, once with an error that can pass and once with a read that the forge lacks.
func TestReason_AReadThatFailsIsTransientAndAMissingCapabilityIsPlain(t *testing.T) {
	t.Parallel()

	workflow := map[string]any{"files": []any{map[string]any{"path": ".github/workflows/ci.yml"}}}
	child := pullJSON(t, map[string]any{"number": 7, "baseRefName": "feat"})

	for name, set := range map[string]func(*world){
		"CanWriteCI": nil, "OpenChangeRequests": nil, "UnresolvedThreads": nil, "Reviews": nil, "PRList": nil, "StackID 5": nil,
		"StackID 7": func(w *world) { w.children, w.stacks[5] = []model.PullRequest{child}, "S" },
	} {
		for want, down := range map[merge.Reason]error{merge.Transient: errDown, merge.Plain: model.ErrNoCapability} {
			w := newWorld(t).set(t, workflow)
			if set != nil {
				set(w)
			}

			w.fails[name], w.down = true, down
			result := w.run(request())

			assert.Equal(t, merge.Refused, result.Stop, name)
			assert.Equal(t, want, result.Reason, "%s: %v", name, down)
		}
	}
}

func TestHandOver_TheNoteSaysWhenCIDidNotRunOnTheHead(t *testing.T) {
	t.Parallel()

	gate := model.Check{Name: model.ContextGate, Bucket: model.CheckPass}
	skipped := model.Check{Name: "test", Workflow: "ci", Bucket: model.CheckSkipping}
	passed := model.Check{Name: "lint", Workflow: "ci", Bucket: model.CheckPass}

	for name, one := range map[string]struct {
		checks []model.Check
		notes  []string
	}{
		"only a status of the engine beside a skip": {[]model.Check{gate, skipped}, []string{"no check passed on #5 (1 reported). CI did not run on this head."}},
		"a pass beside a skip of the draft": {
			[]model.Check{passed, skipped},
			[]string{"1 of 2 checks were skipped on #5 while it was a draft. Wait for the checks of the ready pull request before you merge."},
		},
		"only a pass": {[]model.Check{gate, passed}, []string{}},
		"a pass beside a skip that the project allows": {[]model.Check{passed, {Name: "docs", Workflow: "ci", Bucket: model.CheckSkipping}}, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := draftWorld(t, nil)
			w.checks = one.checks
			req := request()
			req.MaySkip = []string{"docs"}
			result := w.handOver(req)

			assert.Equal(t, merge.Done, result.Stop, all(result))
			assert.ElementsMatch(t, one.notes, result.Notes)
		})
	}

	ready := newWorld(t)
	ready.checks = []model.Check{passed, skipped}

	assert.Empty(t, ready.handOver(request()).Notes, "the skip belongs to a ready pull request")
}
