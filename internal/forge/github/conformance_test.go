package github_test

import (
	"context"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestForge_ConformsToForge(t *testing.T) {
	t.Parallel()

	forgetest.TestForge(t, conformanceForge)
}

func TestForge_AnswersEveryHoleOfAFakeAsAnIncompletePull(t *testing.T) {
	t.Parallel()

	forgetest.TestForgeHoles(t, conformanceForge)
}

func TestForge_DeclaresItsAbilities(t *testing.T) {
	t.Parallel()

	declared := []forge.Ability{
		forge.AbilityStatuses, forge.AbilityOpener, forge.AbilityStacks, forge.AbilitySyncer, forge.AbilityAssignees, forge.AbilityAssociation, forge.AbilityReadyMarks,
		forge.AbilityQueue, forge.AbilityAncestry, forge.AbilityTrees, forge.AbilityLogs, forge.AbilityAlerts, forge.AbilityReviews, forge.AbilityMerged, forge.AbilityThreadResolve, forge.AbilityTags, forge.AbilityRuns, forge.AbilityHolders,
	}

	forgetest.TestForgeAbilities(t, conformanceForge(t, false), declared)
}

func TestPRClosing_ReturnsTheIssuesAPullRequestCloses(t *testing.T) {
	t.Parallel()

	forgetest.CheckClosingRefs(t, conformanceForge(t, false))
}

func TestIssueState_ReturnsOpenOrClosed(t *testing.T) {
	t.Parallel()

	forgetest.CheckIssueState(t, conformanceForge(t, false))
}

// conformanceForge is the forge of the conformance suite over a fake command line that serves pull request 7, or one whose every command fails when broken is true.
func conformanceForge(t *testing.T, broken bool) forge.Forge {
	t.Helper()

	if broken {
		f, _ := failing(t, "boom")

		return f
	}

	return conformanceServing(t)
}

// conformanceServing builds the forge over the fake command line that answers every read of the suite.
func conformanceServing(t *testing.T) forge.Forge {
	t.Helper()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, []any{[]fields{{"user": fields{"login": forgetest.SevenReviewer}, "state": "APPROVED"}}}), "api", "--paginate", "--slurp", "repos/owner/name/pulls/7/reviews")
	run.Plan(forgetest.SevenBody+"\n", "pr", "view", "7", "-R")
	run.Plan(toJSON(t, fields{
		"title": forgetest.SevenTitle, "number": forgetest.Seven, "headRefName": forgetest.SevenBranch, "headRefOid": forgetest.SevenTip, "author": fields{"login": forgetest.SevenReviewer}, "state": forgetest.SevenState, "baseRefName": forgetest.SevenBase, "assignees": []fields{{"login": forgetest.SevenAssignee}},
		"isDraft": true, "labels": []fields{{"name": forgetest.SevenHold}}, "body": forgetest.SevenBody, "reviews": []fields{}, "reviewRequests": []fields{{"login": forgetest.SevenAsked}},
	}), "pr", "view", "7", "--repo")

	whole := func(pr int, drop string) {
		view := fields{"number": pr, "state": forgetest.SevenState, "headRefOid": forgetest.SevenTip, "baseRefName": forgetest.SevenBase, "isDraft": false, "labels": []fields{}, "assignees": []fields{}}
		delete(view, drop)
		run.Plan(toJSON(t, view), "pr", "view", strconv.Itoa(pr), "--repo")
	}
	whole(forgetest.NoHeadPull, "headRefOid")
	whole(forgetest.NoStatePull, "state")
	whole(forgetest.NoBasePull, "baseRefName")
	whole(forgetest.NoDraftPull, "isDraft")
	whole(forgetest.NoLabelsPull, "labels")
	whole(forgetest.NoAssigneesPull, "assignees")
	run.Plan(toJSON(t, []fields{{"number": forgetest.Seven}}), "pr", "list")
	seven := fields{"number": forgetest.Seven, "headRefName": forgetest.SevenBranch, "baseRefName": forgetest.SevenBase, "author": fields{"login": forgetest.SevenReviewer}, "isDraft": false, "title": forgetest.SevenTitle, "labels": labelNodes(forgetest.SevenLabel), "reviewDecision": "APPROVED", "authorAssociation": "OWNER", "isCrossRepository": false}
	other := fields{"number": forgetest.OtherPull, "headRefName": "other", "baseRefName": forgetest.OtherBase, "author": fields{"login": forgetest.SevenAssignee}, "isDraft": true, "title": "Other work", "labels": labelNodes(), "reviewDecision": "", "authorAssociation": "OWNER", "isCrossRepository": false}
	run.PlanContaining(listPages(t, []fields{seven}, []fields{other}), "list:pullRequests(states:OPEN")
	run.Plan(listPages(t, []fields{seven}), "-f", "b="+forgetest.SevenBase)
	run.Plan(listPages(t, []fields{other}), "-f", "b="+forgetest.OtherBase)
	run.Plan(listPages(t, []fields{}), "-f", "b="+forgetest.EmptyBase)
	run.Plan(listPages(t, []fields{{"number": forgetest.OtherPull, "baseRefName": forgetest.HoleBase, "isCrossRepository": false}}), "-f", "b="+forgetest.HoleBase)
	run.PlanContaining(mergedPage(t, "",
		mergedNodeOn(forgetest.MergedSevenPull, forgetest.SevenBase, "Closes #"+strconv.Itoa(forgetest.SevenIssue)),
		mergedNodeOn(forgetest.MergedOtherPull, forgetest.OtherBase, "")), "states:MERGED")
	run.Plan(toJSON(t, fields{"commits": forgetest.SevenCommits, "changed_files": forgetest.SevenFiles}), "api", "repos/owner/name/pulls/7")
	run.Plan(toJSON(t, []any{[]fields{{"commit": fields{"committer": fields{"email": "a@x"}}}, {"committer": fields{"login": "b"}}}}), "api", "--paginate", "--slurp", "repos/owner/name/pulls/7/commits")
	run.Plan(toJSON(t, []fields{{"name": forgetest.SevenCheck, "bucket": "pass", "state": "SUCCESS"}}), "pr", "checks")
	run.Plan(answer(t, forgetest.SevenBase, repo, issueList(2, issue(forgetest.SevenClosing, repo), issue(3, "Other-Org/Other-Repo"))), "-F", "p="+strconv.Itoa(forgetest.Seven))
	run.Plan(answer(t, forgetest.SevenBase, repo, issueList(0)), "-F", "p="+strconv.Itoa(forgetest.NoClosingPull))

	run.Plan(toJSON(t, []any{[]fields{{"body": forgetest.SevenComment}}}), "api", "--paginate", "--slurp", "repos/owner/name/issues/7/comments")
	run.Plan(toJSON(t, []any{[]fields{{"body": forgetest.SevenInline}}}), "api", "--paginate", "--slurp", "repos/owner/name/pulls/7/comments")
	run.Plan(toJSON(t, []fields{{"number": forgetest.Seven}}), "search", "prs")
	run.Plan(toJSON(t, fields{"defaultBranchRef": fields{"name": forgetest.DefaultBranch}}), "repo", "view")
	run.Plan(toJSON(t, fields{"object": fields{"sha": forgetest.SevenTip}}), "api", "repos/owner/name/git/ref/heads/"+forgetest.SevenBranch)
	run.PlanFail(realNotFound, "api", "repos/owner/name/git/ref/heads/"+forgetest.GoneBranch)
	run.Plan("owner/name\n", "api", "repos/owner/name", "--jq", ".full_name")
	run.Plan(forgetest.SevenTitle+"\n", "issue", "view", "7")
	run.Plan(forgetest.IssueOpen+"\n", "issue", "view", strconv.Itoa(forgetest.SevenIssue), "-R", repo, "--json", "state")
	run.Plan(forgetest.IssueClosed+"\n", "issue", "view", strconv.Itoa(forgetest.ClosedIssue), "-R", repo, "--json", "state")
	run.PlanContaining(searchAnswer(t, 1, fields{"number": forgetest.Seven}), "search(query")
	run.Plan("[[]]", "api", "--paginate", "--slurp", "repos/owner/name/check-runs/9/annotations?per_page=100")
	run.Plan("", "pr", "comment")
	run.Plan("", "pr", "ready")
	run.Plan("", "pr", "merge")
	run.Plan("", "pr", "edit")
	run.Plan(forgetest.SevenReviewer+"\n", "api", "user")
	run.Plan("", "api", "-X", "POST", "repos/owner/name/git/refs")
	run.Plan("", "api", "-X", "POST", "repos/owner/name/issues/7/assignees")
	run.Plan(authJSON(t, fields{"scopes": forgetest.ScopeRepo + ", " + forgetest.ScopeWorkflow}), "auth", "status")

	return newForge(t, repo, &moveRunner{Scripted: run, t: t})
}

// moveRunner is the fake command line of the suite with the child move. A merge of the parent that deletes its head branch moves the child onto the base, as GitHub does.
// A merge of the parent that does not delete it moves nothing.
type moveRunner struct {
	*proctest.Scripted

	t     *testing.T
	moved atomic.Bool
}

// Run answers the views of the child and of the other pull request, and records the merge of the parent that deletes the branch. Any other call is the scripted one.
func (m *moveRunner) Run(ctx context.Context, args []string) model.CommandResult {
	if len(args) >= 3 && args[0] == "pr" {
		switch number := args[2]; {
		case args[1] == "merge" && number == strconv.Itoa(forgetest.ParentPull) && slices.Contains(args, "--delete-branch"):
			m.moved.Store(true)
		case args[1] == "view" && number == strconv.Itoa(forgetest.ChildPull):
			return m.view(forgetest.ChildPull, m.childBase())
		case args[1] == "view" && number == strconv.Itoa(forgetest.StaysPull):
			return m.view(forgetest.StaysPull, forgetest.OtherBase)
		}
	}

	return m.Scripted.Run(ctx, args)
}

// childBase is the base of the child: its parent branch until the merge moves it.
func (m *moveRunner) childBase() string {
	if m.moved.Load() {
		return forgetest.SevenBase
	}

	return forgetest.ParentBranch
}

// view is the answer of gh pr view for a pull request of the move.
func (m *moveRunner) view(pr int, base string) model.CommandResult {
	return model.CommandResult{Stdout: toJSON(m.t, fields{
		"number": pr, "state": forgetest.SevenState, "headRefOid": forgetest.SevenTip, "baseRefName": base, "isDraft": false, "labels": []fields{}, "assignees": []fields{},
	})}
}
