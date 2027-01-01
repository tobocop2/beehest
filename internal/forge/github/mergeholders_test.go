package github_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

// writer is an author as a GraphQL answer gives it: the account, which is nil for one that is gone, and the association.
type writer struct {
	account     any
	association any
}

func person(login string, number int, association any) writer {
	return writer{fields{"login": login, "type": "User", "databaseId": number}, association}
}

// listedAuthors is the list of a project that trusts ana.
var listedAuthors = model.TrustedAuthors{"ana": 7}

// reviewers is each kind of author, with whether its review or its thread holds the merge of a pull request of the owner when only related accounts hold it.
func reviewers() map[string]struct {
	by    writer
	holds bool
} {
	return map[string]struct {
		by    writer
		holds bool
	}{
		"owner":                           {person("boss", 1, "OWNER"), true},
		"member":                          {person("mel", 2, "MEMBER"), true},
		"collaborator":                    {person("cole", 3, "COLLABORATOR"), true},
		"contributor":                     {person("cora", 4, "CONTRIBUTOR"), true},
		"none":                            {person("eve", 5, "NONE"), false},
		"first-time contributor":          {person("eve", 5, "FIRST_TIME_CONTRIBUTOR"), false},
		"first timer":                     {person("eve", 5, "FIRST_TIMER"), false},
		"listed by the project":           {person("ana", 7, "NONE"), true},
		"the login of a listed account":   {person("ana", 8, "NONE"), false},
		"bot":                             {writer{fields{"login": "coderabbitai", "type": "Bot", "databaseId": 9}, "NONE"}, true},
		"unreadable: no association":      {person("eve", 5, nil), true},
		"unreadable: an unknown word":     {person("eve", 5, "FRIEND"), true},
		"unreadable: a gone account":      {writer{nil, "NONE"}, true},
		"an account of an import tool":    {person("eve", 5, "MANNEQUIN"), true},
		"a login of a bot with no type":   {writer{fields{"login": "renovate[bot]"}, "NONE"}, true},
		"a person with no account type":   {writer{fields{"login": "eve"}, "NONE"}, false},
		"unreadable: an empty account":    {writer{fields{}, "NONE"}, true},
		"unreadable: nothing was given":   {writer{nil, nil}, true},
		"a listed account with no number": {writer{fields{"login": "ana", "type": "User"}, "NONE"}, false},
	}
}

// authors is each kind of pull request, with whether it is the owner's.
func authors() map[string]struct {
	by  writer
	own bool
} {
	return map[string]struct {
		by  writer
		own bool
	}{
		"own":                     {person("boss", 1, "OWNER"), true},
		"own by the list":         {person("ana", 7, "MEMBER"), true},
		"of a member":             {person("mel", 2, "MEMBER"), false},
		"of a contributor":        {person("cora", 4, "CONTRIBUTOR"), false},
		"of a stranger":           {person("eve", 5, "NONE"), false},
		"of an unreadable author": {writer{nil, nil}, false},
	}
}

// pullBy adds the author to the pull request part of an answer.
func pullBy(pull fields, by writer) fields {
	pull["author"], pull["authorAssociation"] = by.account, by.association

	return pull
}

func commentBy(by writer) fields {
	return fields{"author": by.account, "authorAssociation": by.association, "body": "text", "url": "https://x/c/1"}
}

// requestBy is the part of a pull request that holds one standing change request of the author.
func requestBy(by writer) fields {
	return fields{"latestOpinionatedReviews": fields{"totalCount": 1, "nodes": []fields{
		{"author": by.account, "authorAssociation": by.association, "state": "CHANGES_REQUESTED", "commit": fields{"oid": "0123456789"}},
	}}}
}

// threadsBy is the part of a pull request that holds one open thread with a comment of each author.
func threadsBy(writers ...writer) fields {
	notes := make([]fields, len(writers))
	for i, by := range writers {
		notes[i] = commentBy(by)
	}

	return fields{"reviewThreads": fields{"totalCount": 1, "nodes": []fields{threadNode("T1", false, "a.go", 1, len(notes), notes...)}}}
}

// heldRun answers the read of the change requests and the read of the threads of pull request 7.
func heldRun(t *testing.T, requests, threads fields) *proctest.Scripted {
	t.Helper()

	run := &proctest.Scripted{}
	run.PlanContaining(graph(t, requests), changesMark)
	run.PlanContaining(graph(t, threads), threadsMark)

	return run
}

// held counts the change requests and the open threads that hold the merge of pull request 7.
func held(t *testing.T, f *github.Forge) (requests, threads int) {
	t.Helper()

	standing, err := f.OpenChangeRequests(t.Context(), 7)
	require.NoError(t, err)

	open, err := f.UnresolvedThreads(t.Context(), 7)
	require.NoError(t, err)

	return len(standing), len(open)
}

// countOf is 1 for true and 0 for false.
func countOf(holds bool) int {
	if holds {
		return 1
	}

	return 0
}

func TestMergeHolders_RelatedSetsAsideOnlyAStrangerOnAPullRequestOfTheOwner(t *testing.T) {
	t.Parallel()

	maintainer := person("mel", 2, "MEMBER")

	for pullName, pull := range authors() {
		for reviewerName, reviewer := range reviewers() {
			t.Run(pullName+"/"+reviewerName, func(t *testing.T) {
				t.Parallel()

				want := countOf(reviewer.holds || !pull.own)

				f := newForge(t, repo, heldRun(t, pullBy(requestBy(reviewer.by), pull.by), pullBy(threadsBy(reviewer.by), pull.by)))
				requests, threads := held(t, f.Trusting(listedAuthors).HeldBy(model.HoldersRelated))

				assert.Equal(t, want, requests, "the change request")
				assert.Equal(t, want, threads, "the open thread")

				f = newForge(t, repo, heldRun(t, pullBy(requestBy(reviewer.by), pull.by), pullBy(threadsBy(reviewer.by, maintainer), pull.by)))
				_, threads = held(t, f.Trusting(listedAuthors).HeldBy(model.HoldersRelated))

				assert.Equal(t, 1, threads, "the thread in which a maintainer wrote too")
			})
		}
	}
}

func TestMergeHolders_TheDefaultCountsEveryAccount(t *testing.T) {
	t.Parallel()

	for _, holders := range []model.MergeHolders{"", model.HoldersAnyone} {
		for name, reviewer := range reviewers() {
			t.Run(string(holders)+"/"+name, func(t *testing.T) {
				t.Parallel()

				owner := person("boss", 1, "OWNER")
				f := newForge(t, repo, heldRun(t, pullBy(requestBy(reviewer.by), owner), pullBy(threadsBy(reviewer.by), owner)))

				requests, threads := held(t, f.Trusting(listedAuthors).HeldBy(holders))

				assert.Equal(t, 1, requests)
				assert.Equal(t, 1, threads)
			})
		}
	}
}

func TestMergeHolders_AThreadThatWasNotReadInFullHolds(t *testing.T) {
	t.Parallel()

	stranger, owner := person("eve", 5, "NONE"), person("boss", 1, "OWNER")

	for name, thread := range map[string]fields{
		"more comments than one page": threadNode("T1", false, "a.go", 1, 101, commentBy(stranger)),
		"no comment":                  threadNode("T1", false, "a.go", 1, 0),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			threads := fields{"reviewThreads": fields{"totalCount": 1, "nodes": []fields{thread}}}
			f := newForge(t, repo, heldRun(t, pullBy(requestBy(stranger), owner), pullBy(threads, owner)))

			requests, open := held(t, f.HeldBy(model.HoldersRelated))

			assert.Zero(t, requests)
			assert.Equal(t, 1, open)
		})
	}
}

func TestMergeHolders_AThreadThatIsSetAsideStaysInTheListOfTheThreads(t *testing.T) {
	t.Parallel()

	owner := person("boss", 1, "OWNER")
	f := newForge(t, repo, heldRun(t, fields{}, pullBy(threadsBy(person("eve", 5, "NONE")), owner)))

	threads, err := f.HeldBy(model.HoldersRelated).ReviewThreads(t.Context(), 7)

	require.NoError(t, err)
	require.Len(t, threads, 1)
	assert.True(t, threads[0].Aside)
	assert.False(t, threads[0].Resolved)
	assert.Equal(t, "text", threads[0].Comments[0].Text)
}

// stranded is a pull request of the batched read with one change request and one open thread.
func stranded(number int) fields {
	node := batchedNode()
	node["number"] = number
	node["latestOpinionatedReviews"] = fields{"totalCount": 1, "nodes": []fields{{"author": login("eve"), "state": "CHANGES_REQUESTED", "commit": fields{"oid": "0123456789"}}}}
	node["reviewThreads"] = fields{"totalCount": 1, "nodes": []fields{{"isResolved": false}}}

	return node
}

func TestMergeHolders_TheQueueAndTheSweepCountWhatTheMergeCounts(t *testing.T) {
	t.Parallel()

	owner := person("boss", 1, "OWNER")

	for name, test := range map[string]struct {
		holders model.MergeHolders
		by      writer
		want    int
		calls   int
	}{
		"related, a stranger":   {model.HoldersRelated, person("eve", 5, "NONE"), 0, 3},
		"related, a maintainer": {model.HoldersRelated, person("mel", 2, "MEMBER"), 1, 3},
		"anyone, a stranger":    {model.HoldersAnyone, person("eve", 5, "NONE"), 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := heldRun(t, pullBy(requestBy(test.by), owner), pullBy(threadsBy(test.by), owner))
			run.PlanContaining(searchAnswer(t, 1, stranded(7)), ownMarker)

			got, err := newForge(t, repo, run).HeldBy(test.holders).OwnPulls(t.Context(), "boss")

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Len(t, got[0].ChangeRequests, test.want)
			assert.Equal(t, test.want, got[0].OpenThreads)
			assert.True(t, got[0].ChangesKnown)
			assert.True(t, got[0].ThreadsKnown)
			assert.Len(t, run.Calls, test.calls)
		})
	}
}

func TestMergeHolders_APullRequestThatNothingHoldsIsNotReadAgain(t *testing.T) {
	t.Parallel()

	node := batchedNode()
	node["latestOpinionatedReviews"] = fields{"totalCount": 0, "nodes": []fields{}}
	node["reviewThreads"] = fields{"totalCount": 1, "nodes": []fields{{"isResolved": true}}}

	f, run := fixed(t, searchAnswer(t, 1, node))
	got, err := f.HeldBy(model.HoldersRelated).OwnPulls(t.Context(), "boss")

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Zero(t, got[0].OpenThreads)
	assert.Len(t, run.Calls, 1)
}

// approvals answers the list of the reviews with one approval of each account, and the read of the author of the pull request.
func approvals(t *testing.T, pull writer, rows ...fields) *proctest.Scripted {
	t.Helper()

	run := &proctest.Scripted{}
	run.Plan(toJSON(t, [][]fields{rows}), "api", "--paginate", "--slurp", "repos/"+repo+"/pulls/7/reviews")
	run.PlanContaining(toJSON(t, fields{"data": fields{"repository": fields{"issueOrPullRequest": pullBy(fields{}, pull)}}}), "issueOrPullRequest")

	return run
}

func approvalBy(login string, number int, association, state string) fields {
	return fields{"user": fields{"login": login, "id": number}, "author_association": association, "state": state, "commit_id": "abc"}
}

func TestMergeHolders_AnApprovalOfAStrangerIsSetAsideOnAPullRequestOfTheOwner(t *testing.T) {
	t.Parallel()

	rows := []fields{
		approvalBy("eve", 5, "NONE", "APPROVED"), approvalBy("mel", 2, "MEMBER", "APPROVED"), approvalBy("ana", 7, "NONE", "APPROVED"),
		approvalBy("helper[bot]", 9, "NONE", "APPROVED"), approvalBy("eve", 5, "NONE", "COMMENTED"),
	}

	for name, test := range map[string]struct {
		holders model.MergeHolders
		pull    writer
		want    []bool
		calls   int
	}{
		"own":             {model.HoldersRelated, person("boss", 1, "OWNER"), []bool{true, false, false, false, false}, 2},
		"another account": {model.HoldersRelated, person("cora", 4, "CONTRIBUTOR"), make([]bool, 5), 2},
		"the default":     {"", person("boss", 1, "OWNER"), make([]bool, 5), 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := approvals(t, test.pull, rows...)
			reviews, err := newForge(t, repo, run).Trusting(listedAuthors).HeldBy(test.holders).Reviews(t.Context(), 7)
			require.NoError(t, err)

			aside := make([]bool, len(reviews))
			for i, review := range reviews {
				aside[i] = review.Aside
			}

			assert.Equal(t, test.want, aside)
			assert.Len(t, run.Calls, test.calls)
		})
	}
}

func TestMergeHolders_TheReviewsAreAnErrorWhenTheAuthorOfThePullRequestCannotBeRead(t *testing.T) {
	t.Parallel()

	run := approvals(t, person("boss", 1, "OWNER"), approvalBy("eve", 5, "NONE", "APPROVED"))
	run.PlanContainingFail("issueOrPullRequest")

	_, err := newForge(t, repo, run).HeldBy(model.HoldersRelated).Reviews(t.Context(), 7)

	require.ErrorContains(t, err, "cannot read who wrote issue or pull request #7")
}

func TestMergeHolders_TheForgeKeepsTheSettingAndTheList(t *testing.T) {
	t.Parallel()

	f := newForge(t, repo, &proctest.Scripted{})

	assert.Empty(t, f.MergeHolders())
	assert.Equal(t, model.HoldersRelated, f.HeldBy(model.HoldersRelated).Trusting(listedAuthors).MergeHolders())
}
