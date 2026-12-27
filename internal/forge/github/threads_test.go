package github_test

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

// note is one comment of a thread as the thread query lists it.
func note(id, login, kind, association, body string) fields {
	return fields{
		"id": id, "author": fields{"login": login, "type": kind}, "authorAssociation": association, "body": body,
		"url": "https://github.com/o/n/pull/7#discussion_r" + id, "createdAt": "2026-01-01T00:00:00Z",
	}
}

// threadNode is one review thread of the thread query. total is the count of comments that the thread holds, and notes the comments of the first page.
func threadNode(id string, resolved bool, path, line any, total int, notes ...fields) fields {
	return fields{"id": id, "isResolved": resolved, "path": path, "line": line, "comments": fields{"totalCount": total, "nodes": notes}}
}

// threadPage is the answer of the thread query for a pull request that holds the threads.
func threadPage(t *testing.T, threads ...fields) string {
	t.Helper()

	return graph(t, fields{"reviewThreads": fields{"totalCount": len(threads), "nodes": threads}})
}

// manyNotes are n comments by one author.
func manyNotes(n int) []fields {
	notes := make([]fields, n)
	for i := range notes {
		notes[i] = note(strconv.Itoa(i), "gz", "User", "MEMBER", "text "+strconv.Itoa(i))
	}

	return notes
}

func TestReviewThreads_ReadsEveryCommentWithItsAuthorAndText(t *testing.T) {
	t.Parallel()

	gone := fields{"id": "c4", "author": nil, "authorAssociation": "NONE", "body": "from a deleted account", "url": "https://x/c/4", "createdAt": "2026-01-04T00:00:00Z"}
	f, _ := fixed(t, threadPage(t,
		threadNode("T1", false, "a.go", 12, 4,
			note("c1", "gz", "User", "MEMBER", "first"),
			note("c2", "coderabbitai", "Bot", "NONE", "bot by type"),
			note("c3", "renovate[bot]", "User", "NONE", "bot by login"),
			gone,
		),
		threadNode("T2", true, "b.go", 3, 1, note("c5", "gz", "User", "OWNER", "done")),
	))

	threads, err := f.ReviewThreads(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, threads, 2)

	open := threads[0]
	assert.Equal(t, "T1", open.ID)
	assert.False(t, open.Resolved)
	assert.Equal(t, "a.go", open.Path)
	assert.Equal(t, 12, open.Line)
	assert.False(t, open.More)
	require.Len(t, open.Comments, 4)
	assert.Equal(t, model.ThreadNote{Author: "gz", Association: "MEMBER", Text: "first", URL: "https://github.com/o/n/pull/7#discussion_r" + "c1", CreatedAt: "2026-01-01T00:00:00Z"}, open.Comments[0])
	assert.True(t, open.Comments[1].Bot, "a GraphQL type Bot is a bot")
	assert.True(t, open.Comments[2].Bot, "a login that ends in [bot] is a bot")
	assert.Equal(t, model.ThreadNote{Association: "NONE", Text: "from a deleted account", URL: "https://x/c/4", CreatedAt: "2026-01-04T00:00:00Z"}, open.Comments[3], "an author that is gone has an empty login and is no bot")
	assert.True(t, threads[1].Resolved)
}

func TestFeedback_OnlyAListedAccountWithItsNumberIsNotForeign(t *testing.T) {
	t.Parallel()

	list := model.TrustedAuthors{"ana": 7}
	want := []bool{false, true, true}

	listed, other, unknown := note("c1", "Ana", "User", "MEMBER", "a"), note("c2", "ana", "User", "MEMBER", "b"), note("c3", "ana", "User", "MEMBER", "c")
	listed["author"] = fields{"login": "Ana", "type": "User", "databaseId": 7}
	other["author"] = fields{"login": "ana", "type": "User", "databaseId": 8}

	f, _ := fixed(t, threadPage(t, threadNode("T1", false, "a.go", 1, 3, listed, other, unknown)))
	threads, err := f.Trusting(list).ReviewThreads(t.Context(), 7)
	require.NoError(t, err)
	require.Len(t, threads, 1)

	rows := toJSON(t, [][]fields{{
		{"id": 1, "user": fields{"login": "Ana", "id": 7}, "author_association": "MEMBER", "body": "a", "state": "APPROVED"},
		{"id": 2, "user": fields{"login": "ana", "id": 8}, "author_association": "MEMBER", "body": "b", "state": "APPROVED"},
		{"id": 3, "user": nil, "author_association": "MEMBER", "body": "c", "state": "APPROVED"},
	}})

	f, _ = fixed(t, rows)
	f = f.Trusting(list)

	reviews, err := f.Reviews(t.Context(), 7)
	require.NoError(t, err)
	require.Len(t, reviews, len(want))

	comments, err := f.Comments(t.Context(), 7)
	require.NoError(t, err)
	require.Len(t, comments, len(want))

	for i, foreign := range want {
		assert.Equal(t, foreign, threads[0].Comments[i].Foreign(), "comment %d of the thread", i)
		assert.Equal(t, foreign, reviews[i].Foreign(), "review %d", i)
		assert.Equal(t, foreign, comments[i].Foreign(), "conversation comment %d", i)
		assert.Equal(t, model.AssociationMember, reviews[i].AuthorAssociation, "the approval rule reads what the forge says")
	}

	assert.Equal(t, "Ana", reviews[0].User.Login)
	assert.Equal(t, "a", comments[0].Body)
	assert.Equal(t, int64(1), comments[0].ID)
}

func TestReviewThreads_AThreadOfMoreThanOneHundredCommentsIsFlaggedMoreAndNeverRefused(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, threadPage(t,
		threadNode("long", false, "a.go", 3, 150, manyNotes(100)...),
		threadNode("exact", false, "b.go", 4, 100, manyNotes(100)...),
	))

	threads, err := f.ReviewThreads(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, threads, 2)
	assert.True(t, threads[0].More, "a thread whose total is above the comments of the page is flagged")
	assert.Len(t, threads[0].Comments, 100)
	assert.False(t, threads[1].More, "a thread whose total is the comments of the page is no more")
}

func TestUnresolvedThreads_AThreadOfMoreThanOneHundredCommentsStillGivesItsLocator(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, threadPage(t, threadNode("long", false, "a.go", 3, 150, manyNotes(100)...)))

	threads, err := f.UnresolvedThreads(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, threads, 1)
	assert.Equal(t, "a.go:3 gz https://github.com/o/n/pull/7#discussion_r0", threads[0].Where())
}

func TestReviewThreads_AnOutdatedThreadHasLineZeroAndTheRowKeepsItsPath(t *testing.T) {
	t.Parallel()

	f, _ := fixed(t, threadPage(t, threadNode("old", false, "a.go", nil, 1, note("c1", "gz", "User", "MEMBER", "outdated"))))

	threads, err := f.ReviewThreads(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, threads, 1)
	assert.Equal(t, "a.go", threads[0].Path)
	assert.Equal(t, 0, threads[0].Line, "a null line is line 0")

	open, err := f.UnresolvedThreads(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, "a.go:null gz https://github.com/o/n/pull/7#discussion_rc1", open[0].Where())
}

func TestReviewThreads_AFailedReadIsRefused(t *testing.T) {
	t.Parallel()

	f, _ := failing(t, "boom")

	_, err := f.ReviewThreads(context.Background(), 7)
	require.Error(t, err)
}

// threadRunner is a fake gh that serves the thread query and the resolve mutation of the conformance suite. Pull request 7 holds an open thread with a reply and a resolved thread.
// ManyThreadsPull holds more threads than one page. The mutation resolves the thread that the t argument names, so a later read shows it as resolved.
type threadRunner struct {
	t        *testing.T
	mu       sync.Mutex
	resolved map[string]bool
}

func (r *threadRunner) Run(_ context.Context, args []string) model.CommandResult {
	r.mu.Lock()
	defer r.mu.Unlock()

	joined := strings.Join(args, " ")

	switch {
	case strings.Contains(joined, "resolveReviewThread"):
		id := argValue(args, "t=")
		r.resolved[id] = true

		return model.CommandResult{Stdout: `{"data":{"resolveReviewThread":{"thread":{"id":"` + id + `","isResolved":true}}}}`}
	case strings.Contains(joined, "reviewThreads("):
		return r.read(argValue(args, "p="))
	}

	return model.CommandResult{ExitCode: 1, Stderr: "the fake serves no such call"}
}

// read answers the thread query for the pull request.
func (r *threadRunner) read(pr string) model.CommandResult {
	if pr == strconv.Itoa(forgetest.ManyThreadsPull) {
		many := make([]fields, 100)
		for i := range many {
			many[i] = threadNode("m"+strconv.Itoa(i), true, "a.go", 1, 1, note("c", "gz", "User", "MEMBER", "x"))
		}

		return model.CommandResult{Stdout: graph(r.t, fields{"reviewThreads": fields{"totalCount": 101, "nodes": many}})}
	}

	open := threadNode(forgetest.ThreadOpen, r.resolved[forgetest.ThreadOpen], forgetest.ThreadPath, forgetest.ThreadLine, 2,
		note("o1", "gz", "User", "MEMBER", forgetest.ThreadOpenText), note("o2", "gz", "User", "MEMBER", forgetest.ThreadReplyText))
	done := threadNode(forgetest.ThreadDone, true, "b.go", 1, 1, note("d1", "gz", "User", "MEMBER", forgetest.ThreadDoneText))

	return model.CommandResult{Stdout: graph(r.t, fields{"reviewThreads": fields{"totalCount": 2, "nodes": []fields{open, done}}})}
}

// argValue is the value of the first argument that starts with prefix.
func argValue(args []string, prefix string) string {
	for _, arg := range args {
		if value, found := strings.CutPrefix(arg, prefix); found {
			return value
		}
	}

	return ""
}

// threadTarget builds the forge of the conformance checks over a fresh fake gh.
func threadTarget(t *testing.T) forgetest.ThreadTarget {
	t.Helper()

	return newForge(t, repo, &threadRunner{t: t, resolved: map[string]bool{}})
}

func TestConformance_ThreadsAgainstTheFakeServer(t *testing.T) {
	t.Parallel()

	checks := map[string]func(forgetest.Reporter, forgetest.ThreadTarget){
		"reads":      forgetest.CheckThreadReads,
		"projection": forgetest.CheckThreadProjection,
		"resolve":    forgetest.CheckThreadResolve,
		"unknown":    forgetest.CheckThreadUnknown,
		"many":       forgetest.CheckThreadsMany,
	}

	for name, run := range checks {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run(t, threadTarget(t))
		})
	}

	t.Run("fails", func(t *testing.T) {
		t.Parallel()

		f, _ := failing(t, "boom")

		forgetest.CheckThreadsFail(t, f)
	})
}

// resolveForge is a forge over a scripted gh that serves the thread read and the mutation with the answers.
func resolveForge(t *testing.T, read, mutation string, mutationExit int) (forge.ThreadResolver, *proctest.Scripted) {
	t.Helper()

	run := &proctest.Scripted{}
	run.PlanContaining(read, "reviewThreads(")
	run.PlanResult(model.CommandResult{Stdout: mutation, ExitCode: mutationExit, Stderr: "boom"}, "query=mutation($t:ID!){resolveReviewThread(input:{threadId:$t}){thread{id isResolved}}}")

	return newForge(t, repo, run), run
}

const resolvedAnswer = `{"data":{"resolveReviewThread":{"thread":{"id":"T1","isResolved":true}}}}`

func TestResolveThread_ResolvesAnOpenThreadWithTheMutation(t *testing.T) {
	t.Parallel()

	read := threadPage(t, threadNode("T1", false, "a.go", 3, 1, note("c1", "gz", "User", "MEMBER", "x")))
	resolver, run := resolveForge(t, read, resolvedAnswer, 0)

	changed, err := resolver.ResolveThread(context.Background(), 7, "T1")
	require.NoError(t, err)
	assert.True(t, changed)
	require.Len(t, run.Calls, 2)
	assert.Contains(t, run.Calls[1], "t=T1")
}

func TestResolveThread_AThreadThatIsResolvedAlreadyWritesNothing(t *testing.T) {
	t.Parallel()

	read := threadPage(t, threadNode("T1", true, "a.go", 3, 1, note("c1", "gz", "User", "MEMBER", "x")))
	resolver, run := resolveForge(t, read, resolvedAnswer, 0)

	changed, err := resolver.ResolveThread(context.Background(), 7, "T1")
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Len(t, run.Calls, 1, "only the read ran")
}

func TestResolveThread_AnIdThatIsNoThreadOfThePullRequestIsRefusedBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	read := threadPage(t, threadNode("T1", false, "a.go", 3, 1, note("c1", "gz", "User", "MEMBER", "x")))
	resolver, run := resolveForge(t, read, resolvedAnswer, 0)

	_, err := resolver.ResolveThread(context.Background(), 7, "other")
	require.ErrorContains(t, err, "pull request 7 has no review thread other")
	assert.Len(t, run.Calls, 1)
}

func TestResolveThread_AFailedReadIsRefusedBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	f, run := failing(t, "boom")

	_, err := f.ResolveThread(context.Background(), 7, "T1")
	require.Error(t, err)
	assert.Len(t, run.Calls, 1)
}

func TestResolveThread_RefusesAMutationThatFailsOrAnswersWrong(t *testing.T) {
	t.Parallel()

	read := threadPage(t, threadNode("T1", false, "a.go", 3, 1, note("c1", "gz", "User", "MEMBER", "x")))
	base := "cannot resolve thread T1 of pull request 7"

	tests := []struct {
		name   string
		answer string
		exit   int
		want   string
	}{
		{"the_command_fails", "", 1, base},
		{"not_json", "not json", 0, base + ": cannot read the answer of `gh api graphql`"},
		{"no_data", `{"data":null}`, 0, base + ": the answer does not show the thread as resolved"},
		{"no_mutation_answer", `{"data":{"resolveReviewThread":null}}`, 0, base + ": the answer does not show the thread as resolved"},
		{"no_thread", `{"data":{"resolveReviewThread":{"thread":null}}}`, 0, base + ": the answer does not show the thread as resolved"},
		{"another_thread", `{"data":{"resolveReviewThread":{"thread":{"id":"T2","isResolved":true}}}}`, 0, base + ": the answer does not show the thread as resolved"},
		{"not_resolved", `{"data":{"resolveReviewThread":{"thread":{"id":"T1","isResolved":false}}}}`, 0, base + ": the answer does not show the thread as resolved"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			resolver, _ := resolveForge(t, read, tt.answer, tt.exit)

			changed, err := resolver.ResolveThread(context.Background(), 7, "T1")
			require.Error(t, err)
			assert.False(t, changed)
			assert.True(t, strings.HasPrefix(err.Error(), tt.want), err.Error())
		})
	}
}
