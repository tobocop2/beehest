package preflight_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
)

var (
	head  = strings.Repeat("1", 40)
	other = strings.Repeat("2", 40)

	errDown = errors.New("down")
)

// fake serves one pull request. The view is the JSON that gh prints; the branch is gone or not.
type fake struct {
	view       string
	viewErr    error
	branchGone bool
	branchErr  error
	fields     []string
	branches   []string
}

func (f *fake) PRView(_ context.Context, _ int, fields ...string) (model.PullRequest, error) {
	f.fields = fields
	if f.viewErr != nil {
		return model.PullRequest{}, f.viewErr
	}

	pull, err := model.Decode[model.PullRequest]("gh pr view", f.view)

	return pull, err
}

func (f *fake) BranchRef(_ context.Context, branch string) (string, bool, error) {
	f.branches = append(f.branches, branch)

	return head, !f.branchGone, f.branchErr
}

type pull struct {
	state string
	base  string
	gone  bool
}

func open() pull { return pull{state: "OPEN", base: "main"} }

func (p pull) fake(t *testing.T) *fake {
	t.Helper()

	data, err := json.Marshal(map[string]any{
		"number": 1, "state": p.state, "mergedAt": nil, "headRefOid": head, "headRefName": "feature", "baseRefName": p.base,
	})
	require.NoError(t, err)

	return &fake{view: string(data), branchGone: p.gone}
}

func summary(state, base string) string {
	return "pr 1  state " + state + "  head " + head + "  ref feature  base " + base
}

func check(t *testing.T, f *fake, req preflight.Request) preflight.Result {
	t.Helper()

	result, err := preflight.Check(context.Background(), f, req)
	require.NoError(t, err)

	return result
}

func TestCheck_ReadsThePullRequestOnceWithTheFieldsTheChecksNeed(t *testing.T) {
	t.Parallel()

	f := open().fake(t)
	check(t, f, preflight.Request{PR: 1})

	assert.Equal(t, []string{"number", "state", "mergedAt", "headRefOid", "headRefName", "baseRefName"}, f.fields)
	assert.Equal(t, []string{"feature"}, f.branches)
}

func TestCheck_AnUnchangedPullRequestReportsOK(t *testing.T) {
	t.Parallel()

	result := check(t, open().fake(t), preflight.Request{PR: 1})

	assert.Equal(t, preflight.Unchanged, result.Stop)
	assert.Equal(t, summary("OPEN", "main"), result.Summary)
	assert.Equal(t, []string{"OK: #1 is unchanged in every respect this checks."}, result.Lines)
	assert.True(t, result.OK())
}

func TestCheck_EachStopHasItsCodeAndRecovery(t *testing.T) {
	t.Parallel()

	merged, closed, gone, retarget := open(), open(), open(), open()
	merged.state, merged.gone = "MERGED", true
	closed.state = "CLOSED"
	gone.gone = true
	retarget.base = "other-base"

	tests := []struct {
		name  string
		p     pull
		req   preflight.Request
		want  preflight.Stop
		code  int
		lines []string
	}{
		{"merged", merged, preflight.Request{PR: 1}, preflight.Merged, 3, []string{
			"STOP: #1 is already MERGED. Anything you push to 'feature' now lands on a branch nobody ships.",
			"  Recovery: branch from the CURRENT tip of 'main', re-apply the work, open a NEW pull request,",
			"  and say in its body that it continues #1. Do not reopen a merged pull request.",
		}},
		{"closed_unmerged", closed, preflight.Request{PR: 1}, preflight.Closed, 4, []string{
			"STOP: #1 is CLOSED and not merged. Somebody decided against it while you were working.",
			"  Recovery: read the closing comment before anything else. A close is a decision, and",
			"  reopening it is the maintainer's call, not the caller's.",
		}},
		{"branch_gone", gone, preflight.Request{PR: 1}, preflight.BranchGone, 7, []string{
			"STOP: the head branch 'feature' no longer exists on the remote.",
			"  Recovery: do NOT push, which would recreate it silently. Branch from the current tip of",
			"  'main', re-apply the work, and open a new pull request.",
		}},
		{"head_moved", open(), preflight.Request{PR: 1, ExpectHead: other}, preflight.HeadMoved, 5, []string{
			"STOP: the head moved. You expected " + other + "; the head is now " + head + ".",
			"  Recovery: a review of the old SHA does not describe this one. Re-read the diff between",
			"  them and review the delta, and re-run any gate whose result named the old SHA.",
		}},
		{"base_changed", retarget, preflight.Request{PR: 1, ExpectBase: "main"}, preflight.BaseChanged, 6, []string{
			"STOP: the base changed. You gated against 'main'; it now targets 'other-base'.",
			"  Recovery: a union gate is a statement about one base. Re-cut it against 'other-base'.",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := check(t, tt.p.fake(t), tt.req)
			assert.Equal(t, tt.want, result.Stop)
			assert.Equal(t, tt.code, result.Stop.Code())
			assert.Equal(t, tt.lines, result.Lines)
			assert.False(t, result.OK())
			assert.NotEmpty(t, result.Summary)
		})
	}
}

func TestCheck_AStackedPullRequestPassesOnTheBranchOfItsParentAndOnTheBase(t *testing.T) {
	t.Parallel()

	stacked := preflight.Request{PR: 1, ExpectBase: "main", StackedOn: "parent"}

	tests := []struct {
		name string
		base string
		req  preflight.Request
		want preflight.Stop
	}{
		{"the parent is open", "parent", stacked, preflight.Unchanged},
		{"the forge moved it to the base", "main", stacked, preflight.Unchanged},
		{"a third branch", "other-base", stacked, preflight.BaseChanged},
		{"an answer with no base", "", stacked, preflight.BaseChanged},
		{"the branch of a parent that the request does not name", "parent", preflight.Request{PR: 1, ExpectBase: "main"}, preflight.BaseChanged},
		{"no base to check", "other-base", preflight.Request{PR: 1, StackedOn: "parent"}, preflight.Unchanged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, check(t, pull{state: "OPEN", base: tt.base}.fake(t), tt.req).Stop)
		})
	}
}

func TestCheck_TheStopOrderReportsTheConditionThatMakesTheRestMoot(t *testing.T) {
	t.Parallel()

	all := pull{state: "MERGED", base: "other", gone: true}
	closedGone := pull{state: "CLOSED", base: "main", gone: true}
	goneMoved := pull{state: "OPEN", base: "other", gone: true}
	moved := pull{state: "OPEN", base: "other"}

	tests := []struct {
		name string
		p    pull
		req  preflight.Request
		want preflight.Stop
	}{
		{"merged_over_everything", all, preflight.Request{PR: 1, ExpectHead: other, ExpectBase: "main"}, preflight.Merged},
		{"closed_over_branch", closedGone, preflight.Request{PR: 1}, preflight.Closed},
		{"branch_over_head_and_base", goneMoved, preflight.Request{PR: 1, ExpectHead: other, ExpectBase: "main"}, preflight.BranchGone},
		{"head_over_base", moved, preflight.Request{PR: 1, ExpectHead: other, ExpectBase: "main"}, preflight.HeadMoved},
		{"base_alone", moved, preflight.Request{PR: 1, ExpectBase: "main"}, preflight.BaseChanged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, check(t, tt.p.fake(t), tt.req).Stop)
		})
	}
}

func TestCheck_AMatchingHeadAndBasePass(t *testing.T) {
	t.Parallel()

	assert.True(t, check(t, open().fake(t), preflight.Request{PR: 1, ExpectHead: head, ExpectBase: "main"}).OK())
}

func TestLate_IsAStopThatNamesBothHeadsAndDoesNotSayThatTheHeadMoved(t *testing.T) {
	t.Parallel()

	moved := check(t, open().fake(t), preflight.Request{PR: 1, ExpectHead: other})
	require.Equal(t, head, moved.Head)

	late := moved.Late(other)

	assert.Equal(t, preflight.HeadLate, late.Stop)
	assert.False(t, late.OK())
	assert.Equal(t, moved.Summary, late.Summary)
	assert.Equal(t, "STOP: the forge still gives "+head+", the head from before the push of "+other+".", late.Lines[0])
	assert.NotContains(t, strings.Join(late.Lines, "\n"), "moved")
}

func TestCheck_AShortOrLongSHAIsRefusedRatherThanCompared(t *testing.T) {
	t.Parallel()

	for _, sha := range []string{"abc1234", strings.Repeat("1", 39), strings.Repeat("1", 41)} {
		result := check(t, open().fake(t), preflight.Request{PR: 1, ExpectHead: sha})

		assert.Equal(t, preflight.Refused, result.Stop, sha)
		assert.Equal(t, 2, result.Stop.Code())
		assert.Equal(t, []string{"REFUSE: the expected head needs the full 40-character SHA, got '" + sha + "'."}, result.Lines)
		assert.Equal(t, summary("OPEN", "main"), result.Summary)
	}
}

func TestCheck_AnAnswerThatCannotBeUsedIsARefusal(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"empty":       "",
		"null":        "null",
		"an_array":    "[]",
		"not_json":    "not json",
		"no_state":    `{"headRefName":"feature"}`,
		"null_state":  `{"state":null,"headRefName":"feature"}`,
		"int_state":   `{"state":3,"headRefName":"feature"}`,
		"no_head_ref": `{"state":"OPEN"}`,
	}
	for name, view := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := preflight.Check(context.Background(), &fake{view: view}, preflight.Request{PR: 1})

			var unread *preflight.ReadError
			require.ErrorAs(t, err, &unread)
			assert.Equal(t, "cannot read #1", err.Error())
		})
	}
}

func TestCheck_AFailedReadIsARefusalThatKeepsItsCause(t *testing.T) {
	t.Parallel()

	_, err := preflight.Check(context.Background(), &fake{viewErr: errDown}, preflight.Request{PR: 1})
	require.ErrorIs(t, err, errDown)
	assert.Equal(t, "cannot read #1", err.Error())

	_, err = preflight.Check(context.Background(), &fake{view: `{"state":"OPEN","headRefName":"f"}`, branchErr: errDown}, preflight.Request{PR: 1})
	require.ErrorIs(t, err, errDown)
	assert.Equal(t, "cannot read the branch f of #1", err.Error())
}

func TestCheck_AMissingOtherFieldReadsAsNullInTheSummary(t *testing.T) {
	t.Parallel()

	f := &fake{view: `{"state":"OPEN","headRefName":"feature"}`}

	result := check(t, f, preflight.Request{PR: 1})

	assert.Equal(t, "pr 1  state OPEN  head null  ref feature  base null", result.Summary)
	assert.True(t, result.OK())
}

func TestCheck_ALabelOrADraftFlagOrAnAuthorIsNoStop(t *testing.T) {
	t.Parallel()

	f := &fake{view: `{"state":"OPEN","headRefName":"feature","isDraft":true,"labels":[{"name":"hold"}],"author":{"login":"someone"},"assignees":[{"login":"x"}]}`}

	assert.True(t, check(t, f, preflight.Request{PR: 1}).OK(), "the claim stops belong to claim_stop")
}

func TestStop_IsAClosedSetWithTheCodesACallerBranchesOn(t *testing.T) {
	t.Parallel()

	codes := map[preflight.Stop]int{
		preflight.Unchanged: 0, preflight.Refused: 2, preflight.Merged: 3, preflight.Closed: 4, preflight.HeadMoved: 5,
		preflight.BaseChanged: 6, preflight.BranchGone: 7, preflight.HeadLate: 12,
	}
	for stop, code := range codes {
		assert.Equal(t, code, stop.Code(), stop.String())
	}

	assert.Len(t, preflight.Stops(), len(codes))
	assert.Equal(t, "HEAD MOVED", preflight.HeadMoved.String())
	assert.Equal(t, "HEAD LATE", preflight.HeadLate.String())
	assert.Equal(t, "UNKNOWN", preflight.Stop(200).String())
	assert.Equal(t, 2, preflight.Stop(200).Code())
}

func TestCheck_TheRecoveryOfAMergedPullRequestNamesTheBaseTheCallerExpects(t *testing.T) {
	t.Parallel()

	merged := pull{state: "MERGED", base: "integration/s2", gone: true}

	expected := check(t, merged.fake(t), preflight.Request{PR: 1, ExpectBase: "integration/s3"})
	unnamed := check(t, merged.fake(t), preflight.Request{PR: 1})

	assert.Contains(t, expected.Lines[1], "'integration/s3'")
	assert.NotContains(t, expected.Lines[1], "integration/s2")
	assert.Contains(t, unnamed.Lines[1], "'integration/s2'", "a caller that names no base gets the base of the pull request")
}
