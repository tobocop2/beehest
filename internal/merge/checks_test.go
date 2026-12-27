package merge_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

func rows(buckets ...model.CheckBucket) []model.Check {
	found := make([]model.Check, len(buckets))
	for i, bucket := range buckets {
		found[i] = model.Check{Name: fmt.Sprintf("c%d", i), Bucket: bucket}
	}

	return found
}

func TestChecks_Rules(t *testing.T) {
	t.Parallel()

	const (
		pass, fail, pend, skip = model.CheckPass, model.CheckBucket("fail"), model.CheckPending, model.CheckSkipping
	)

	cases := map[string]struct {
		checks []model.Check
		allow  bool
		stop   merge.Stop
		line   string
	}{
		"a failed check":        {rows(pass, fail), false, merge.Refused, "REFUSE: checks are not green: 1 not passing"},
		"a canceled check":      {rows(pass, "cancel"), false, merge.Refused, "REFUSE: checks are not green: 1 not passing"},
		"a pending check":       {rows(pass, pend), false, merge.Refused, "REFUSE: checks still running: 1. Wait for them."},
		"only a skipped check":  {rows(skip), false, merge.Refused, "REFUSE: no check passed (1 reported, 0 passed). CI did not run on this head."},
		"no checks":             {nil, false, merge.Refused, "REFUSE: no check passed (0 reported, 0 passed). CI did not run on this head."},
		"skipped and allowed":   {rows(skip), true, merge.Done, "checks: 0 of 1 passed"},
		"no checks and allowed": {nil, true, merge.Done, "checks: 0 of 0 passed"},
		"a skip beside a pass":  {rows(pass, skip), false, merge.Done, "checks: skipped and not counted as a pass: c1"},
		"fail beside pending":   {rows(fail, pend), false, merge.Refused, "REFUSE: checks are not green: 1 not passing"},
		"pending then fail":     {rows(pend, fail), false, merge.Refused, "REFUSE: checks are not green: 1 not passing"},
		"two skips in order":    {rows(pass, skip, skip), false, merge.Done, "checks: skipped and not counted as a pass: c1,c2"},
		"a check with no name":  {[]model.Check{{Bucket: fail}}, false, merge.Refused, "REFUSE: checks are not green: 1 not passing"},
	}
	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t)
			w.checks = one.checks
			req := request()
			req.AllowNoChecks = one.allow
			result := w.run(req)

			assert.Equal(t, one.stop, result.Stop)
			assert.Contains(t, result.Lines, one.line)

			if one.stop == merge.Refused {
				assert.Equal(t, "       (above refers to #5)", last(result))
				assert.Empty(t, w.writes)
			}
		})
	}
}

// actionsRows are the checks of a lane whose Actions runs were canceled: each job of a workflow names it.
func actionsRows() []model.Check {
	return []model.Check{
		{Name: "test", Workflow: "ci", Bucket: model.CheckPass},
		{Name: "lint", Workflow: "ci", Bucket: "cancel"},
		{Name: "docs", Workflow: "docs", Bucket: model.CheckBucket("fail")},
	}
}

func TestChecks_ALaneMergeWithCIOnceIgnoresACancelledRun(t *testing.T) {
	t.Parallel()

	control := newWorld(t)
	control.checks = actionsRows()
	assert.Equal(t, merge.Refused, control.run(request()).Stop, "control: without the setting a canceled run is a failed check")

	w := newWorld(t)
	w.checks = actionsRows()
	req := request()
	req.LaneOfCIOnce = true
	result := w.run(req)

	assert.Equal(t, merge.Done, result.Stop, "no Actions check counts, and no other check is there to pass")
	assert.Contains(t, result.Lines, "checks: the Actions checks do not count, because Actions runs once on the integration pull request.")
}

func TestChecks_ALaneMergeWithCIOnceStillHonoursEveryOtherCheckAndStatus(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		bucket model.CheckBucket
		line   string
	}{
		"a red status of another system": {"fail", "REFUSE: checks are not green: 1 not passing"},
		"a pending status":               {model.CheckPending, "REFUSE: checks still running: 1. Wait for them."},
	}
	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newWorld(t)
			w.checks = append(actionsRows(), model.Check{Name: "ci/external", Bucket: one.bucket})
			req := request()
			req.LaneOfCIOnce = true
			result := w.run(req)

			assert.Equal(t, merge.Refused, result.Stop)
			assert.Contains(t, result.Lines, one.line)
			assert.Empty(t, w.writes)
		})
	}
}

func TestChecks_ALaneMergeWithCIOnceRefusesWhenTheChecksCannotBeRead(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.fails["PRChecks"] = true
	req := request()
	req.LaneOfCIOnce = true
	result := w.run(req)

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, "REFUSE: cannot read the checks for #5", last(result))
}

func TestChecks_ARedRunAtTheTipStillRefusesTheIntegrationMerge(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.checks = rows(model.CheckPass, model.CheckBucket("fail"))
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, result.Lines, "REFUSE: checks are not green: 1 not passing")
	assert.Empty(t, w.writes)
}

func TestChecks_AGreenRunAtTheTipLetsTheIntegrationMergeGo(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.checks = rows(model.CheckPass)
	result := w.run(request())

	assert.Equal(t, merge.Done, result.Stop)
	assert.Contains(t, result.Lines, "checks: 1 of 1 passed")
}

func TestChecks_UnreadableChecksRefuse(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.fails["PRChecks"] = true
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, "REFUSE: cannot read the checks for #5", last(result))
}

func TestScope_AWorkflowChangeNeedsTheWorkflowScope(t *testing.T) {
	t.Parallel()

	workflow := map[string]any{"files": []any{map[string]any{"path": ".github/workflows/ci.yml"}}}

	cases := map[string]struct {
		ci   model.CIWrite
		want merge.Stop
	}{
		"the token can change CI":    {model.CIWriteYes, merge.Done},
		"the token cannot change CI": {model.CIWriteNo, merge.NoWorkflowScope},
	}
	for name, one := range cases {
		w := newWorld(t).set(t, workflow)
		w.ci = one.ci
		result := w.run(request())

		assert.Equal(t, one.want, result.Stop, name)
		assert.True(t, w.called("CanWriteCI"), name)

		if one.want == merge.NoWorkflowScope {
			assert.Equal(t, 3, result.Stop.Code())
			assert.Equal(t, "REFUSE: #5 touches .github/workflows/ and the token has no workflow scope.", result.Lines[len(result.Lines)-2])
			assert.Contains(t, last(result), "gh auth refresh")
			assert.Empty(t, w.writes)
		}
	}
}

func TestScope_TheWorkflowPrefixNeedsItsTrailingSlash(t *testing.T) {
	t.Parallel()

	other := map[string]any{"files": []any{map[string]any{"path": ".github/workflows"}, map[string]any{"path": "x/.github/workflows/a"}}}
	w := newWorld(t).set(t, other)

	assert.Equal(t, merge.Done, w.run(request()).Stop)
	assert.False(t, w.called("CanWriteCI"))
}

func TestScope_UnreadableScopesRefuse(t *testing.T) {
	t.Parallel()

	w := newWorld(t).set(t, map[string]any{"files": []any{map[string]any{"path": ".github/workflows/ci.yml"}}})
	w.fails["CanWriteCI"] = true
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, "REFUSE: cannot read whether the token can change workflow files, so a workflow change cannot be merged", last(result))
}

func TestScope_AProjectWithCredentialsHoldsAWorkflowChangeForTheOwnerAndReadsNothing(t *testing.T) {
	t.Parallel()

	for _, ci := range []model.CIWrite{model.CIWriteYes, model.CIWriteNo, model.CIWriteUnknown} {
		s := shield(t, full)
		s.set(t, map[string]any{"files": []any{map[string]any{"path": ".github/workflows/ci.yml"}}})
		s.ci = ci

		result := merge.Run(context.Background(), s, credentialed())

		assert.Equal(t, merge.NoWorkflowScope, result.Stop, ci)
		assert.Equal(t, 3, result.Stop.Code(), ci)
		assert.Equal(t, "REFUSE: #5 changes a file in .github/workflows/: the writer token cannot change CI, so the owner lands this change by hand.", last(result), ci)
		assert.False(t, s.called("CanWriteCI"), "a project with credentials reads no CI answer")
		assert.Empty(t, s.writes, ci)
	}
}

func TestScope_AProjectWithNoCredentialsRefusesAWorkflowChangeWhenTheForgeCannotTell(t *testing.T) {
	t.Parallel()

	w := newWorld(t).set(t, map[string]any{"files": []any{map[string]any{"path": ".github/workflows/ci.yml"}}})
	w.ci = model.CIWriteUnknown
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, 2, result.Stop.Code())
	assert.Equal(t, "REFUSE: #5 changes a file in .github/workflows/, and the forge cannot tell whether the token can change workflow files.", last(result))
	assert.True(t, w.called("CanWriteCI"))
	assert.Empty(t, w.writes)
}

func TestScope_AnUnreadableFileListRefusesInsteadOfSkippingTheScopeCheck(t *testing.T) {
	t.Parallel()

	w := newWorld(t).set(t, map[string]any{"files": nil})
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, last(result), "the changed files cannot be read")
	assert.NotContains(t, last(result), "incomplete")
	assert.False(t, w.called("CanWriteCI"))
	assert.Empty(t, w.writes)
}

func TestScope_AFileListThatTheForgeCutRefuses(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.counts = &counts{commits: 1, files: 101}
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, last(result), "the list of changed files is incomplete")
	assert.Empty(t, w.writes)
}

func TestReviews_AStandingChangeRequestRefuses(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.requests = []model.ChangeRequest{{Login: "rev", Commit: "eeeeeeeeeeeeeeee"}, {Login: "rev2", Commit: "ffff"}}
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, "REFUSE: changes requested and still standing (an approval or a dismissal lifts one, a comment does not): 2. Fix what the review asks for, or get the review dismissed.", last(result))
	assert.Contains(t, result.Lines, "change requests: rev@eeeeeeeee,rev2@ffff", "the logins are in the lines of the run record")
	assert.NotContains(t, strings.Join(result.Refusal, "\n"), "rev2")
	assert.Empty(t, w.writes)
}

func TestReviews_NoStandingRequestLetsTheMergeGo(t *testing.T) {
	t.Parallel()

	assert.Equal(t, merge.Done, newWorld(t).run(request()).Stop)
}

func TestReviews_UnreadableReviewsRefuse(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.fails["OpenChangeRequests"] = true

	assert.Equal(t, "REFUSE: the reviews of #5 could not be read, so a standing change request cannot be ruled out.", last(w.run(request())))
}

func TestReviews_AnUnresolvedThreadRefusesWithItsLine(t *testing.T) {
	t.Parallel()

	path, line := "a.go", 3
	w := newWorld(t)
	w.threads = []model.ReviewThread{{Path: &path, Line: &line, First: &model.ThreadComment{Author: model.Account{Login: "rev"}, URL: "https://x/c/1"}}, {}}
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, []string{
		"REFUSE: unresolved review threads on #5 (address each, then resolve the thread):",
		"line 3 https://x/c/1",
		"line null null",
	}, result.Lines[len(result.Lines)-3:])
	assert.Equal(t, []string{"a.go:3 rev https://x/c/1", "null:null null null"}, result.Lines[len(result.Lines)-5:len(result.Lines)-3], "the path and the author are in the lines of the run record")
	assert.Empty(t, w.writes)
}

func TestReviews_UnreadableThreadsRefuse(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.fails["UnresolvedThreads"] = true

	assert.Equal(t, "REFUSE: the review threads of #5 could not all be read, so an unresolved one cannot be ruled out.", last(w.run(request())))
}

func TestAttribution_RefusesWhereverItHides(t *testing.T) {
	t.Parallel()

	texts := []string{
		"Co-Authored-By: Claude <noreply@anthropic.com>",
		"x laude-Session y",
		"Authored-By: Claude",
		"Generated with [Claude Code]",
		"NOREPLY@ANTHROPIC.com",
	}
	for _, text := range texts {
		for _, where := range []string{"body", "messageBody", "messageHeadline"} {
			t.Run(where+" "+text, func(t *testing.T) {
				t.Parallel()

				over := map[string]any{}
				switch where {
				case "body":
					over["body"] = "first\n" + text
				case "messageBody":
					over["commits"] = []any{commitJSON("dev@x", dev, "fix", text)}
				default:
					over["commits"] = []any{commitJSON("dev@x", dev, text, "")}
				}

				w := newWorld(t).set(t, over)
				result := w.run(request())

				assert.Equal(t, merge.Refused, result.Stop)
				assert.Equal(t, "REFUSE: forbidden text on #5. Offending lines:", result.Lines[len(result.Lines)-2])
				assert.Regexp(t, `^  line \d+ matches pattern \d of forbid_text$`, last(result))
				assert.NotContains(t, all(result), text)
				assert.Empty(t, w.writes)
			})
		}
	}
}

func TestAttribution_LineNumbersCountFromTheBody(t *testing.T) {
	t.Parallel()

	result := newWorld(t).set(t, map[string]any{"body": "a\nb\nGenerated with [Claude Code]", "commits": []any{commitJSON("dev@x", dev, "fix", "")}}).run(request())

	assert.Equal(t, "  line 3 matches pattern 4 of forbid_text", last(result))
}

func TestAttribution_AnEmptyBodyAndEmptyMessagesPass(t *testing.T) {
	t.Parallel()

	assert.Equal(t, merge.Done, newWorld(t).set(t, map[string]any{"body": nil, "commits": []any{commitJSON("dev@x", dev, "", "")}}).run(request()).Stop)
}

func TestAuthors_ACommitWithNoLinkedAccountRefuses(t *testing.T) {
	t.Parallel()

	for name, over := range map[string][]any{
		"an unlinked address": {commitJSON("other@x", "", "fix", "")},
		"no author at all":    {map[string]any{"oid": "bbbbbbbbbbbbbbbb", "authors": []any{}}},
	} {
		w := newWorld(t).set(t, map[string]any{"commits": over})
		result := w.run(request())

		assert.Equal(t, merge.Refused, result.Stop, name)
		assert.Contains(t, result.Lines[len(result.Lines)-4], "REFUSE: these commits have no linked account and carry an address other than me@x (1 in all):", name)
		assert.Regexp(t, `^  bbbbbbbbb$`, result.Lines[len(result.Lines)-3], name)
		assert.Empty(t, w.writes, name)
	}
}

func TestAuthors_NoCommitsIsNotClean(t *testing.T) {
	t.Parallel()

	w := newWorld(t).set(t, map[string]any{"commits": []any{}})

	assert.Equal(t, "REFUSE: no commit authors to check; refusing to call that clean", last(w.run(request())))
}

// The error of a sweep is no CI result: a run at the tip that stays canceled still holds the merge into the trunk.
func TestChecks_ACanceledRunAtTheTipStillRefusesTheTrunkMerge(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.checks = []model.Check{{Name: "test", Workflow: "ci", Bucket: "cancel"}}
	result := w.run(request())

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Contains(t, result.Lines, "REFUSE: checks are not green: 1 not passing")
	assert.Empty(t, w.writes)
}

func TestChecks_ACanceledRunOfATagDoesNotStopTheMergeAndIsNamed(t *testing.T) {
	t.Parallel()

	own := model.Check{Name: "test", Workflow: "ci", Event: "pull_request", Bucket: model.CheckPass}
	tag := model.Check{Name: "publish", Workflow: "release", Event: "push", Bucket: model.CheckCancel}

	w := newWorld(t)
	w.checks = []model.Check{own, tag}
	result := w.run(request())

	assert.Equal(t, merge.Done, result.Stop)
	assert.Contains(t, result.Lines, "checks: not counted, a run of another event than the pull request: publish (push)=cancel")
	assert.Contains(t, result.Lines, "checks: 1 of 1 passed")

	for _, line := range result.Lines {
		assert.NotContains(t, line, "check log", "no log is read for a check that does not count")
	}

	red := newWorld(t)
	tag.Event = "pull_request"
	red.checks = []model.Check{own, tag}

	assert.Equal(t, merge.Refused, red.run(request()).Stop, "control: the same run of the pull request is a failed check")
}

func TestChecks_AStatusOfTheEngineIsNeverThePassedCheck(t *testing.T) {
	t.Parallel()

	gate := model.Check{Name: model.ContextGate, Bucket: model.CheckPass}
	skipped := model.Check{Name: "test", Workflow: "ci", Bucket: model.CheckSkipping}

	for name, one := range map[string]struct {
		checks []model.Check
		allow  bool
		stop   merge.Stop
		reason merge.Reason
	}{
		"beside a skipped check":          {[]model.Check{gate, skipped}, false, merge.Refused, merge.Plain},
		"alone":                           {[]model.Check{gate, {Name: model.ContextReview, Bucket: model.CheckPass}}, false, merge.Refused, merge.Plain},
		"alone in a project with no CI":   {[]model.Check{gate}, true, merge.Done, merge.Plain},
		"beside a passed check":           {[]model.Check{gate, {Name: "test", Bucket: model.CheckPass}}, false, merge.Done, merge.Plain},
		"a check run with an engine name": {[]model.Check{{Name: model.ContextGate, Workflow: "ci", Bucket: model.CheckPass}}, false, merge.Done, merge.Plain},
		"a failed one still refuses":      {[]model.Check{{Name: model.ContextGate, Bucket: model.CheckFail}}, true, merge.Refused, merge.Plain},
		"a running one still defers":      {[]model.Check{{Name: model.ContextGate, Bucket: model.CheckPending}}, true, merge.Refused, merge.Transient},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w, req := newWorld(t), request()
			w.checks, req.AllowNoChecks = one.checks, one.allow
			result := w.run(req)

			assert.Equal(t, one.stop, result.Stop, all(result))
			assert.Equal(t, one.reason, result.Reason)
			assert.Equal(t, one.stop == merge.Done, len(w.writes) > 0)
		})
	}
}

func TestChecks_TheRefusalOfAHeadWithNoPassedCheckNamesTheSettingOfTheProject(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.checks = rows(model.CheckSkipping)

	assert.Contains(t, all(w.run(request())), "set `allow_no_checks` to True in the `vars` of the project")
}
