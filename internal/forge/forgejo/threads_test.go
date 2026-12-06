package forgejo

import (
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
)

// codeNote is a code comment as the instance lists it. position is the line of the new side and original the line of the old side, each nil or a number.
// resolver is nil for no account, and the field is always present.
func codeNote(id int, path string, position, original any, at, body string, resolver any) obj {
	return obj{
		"id": id, "user": obj{"login": "ann"}, "path": path, "position": position, "original_position": original, "body": body, "created_at": at,
		"html_url": "https://git.example/o/n/pulls/5#issuecomment-" + strconv.Itoa(id), "resolver": resolver,
	}
}

var bob = obj{"login": "bob"}

func textsOf(thread model.Thread) []string {
	texts := []string{}
	for _, one := range thread.Comments {
		texts = append(texts, one.Text)
	}

	return texts
}

func TestReviewThreads_CommentsOfOneReviewPathSideAndLineFormOneThreadWithTheFirstCommentAsItsId(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {
		codeNote(20, "a.go", 5, nil, "2026-01-02T00:00:00Z", "reply", nil),
		codeNote(10, "a.go", 5, nil, "2026-01-01T00:00:00Z", "root", nil),
		codeNote(30, "a.go", 6, nil, "2026-01-01T00:00:00Z", "other line", nil),
	}})

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, threads, 2)
	assert.Equal(t, "10", threads[0].ID, "the id of the thread is the id of its first comment by time")
	assert.Equal(t, []string{"root", "reply"}, textsOf(threads[0]))
	assert.Equal(t, "a.go", threads[0].Path)
	assert.Equal(t, 5, threads[0].Line)
	assert.Equal(t, "ann", threads[0].Comments[0].Author)
	assert.Equal(t, "https://git.example/o/n/pulls/5#issuecomment-10", threads[0].Comments[0].URL)
	assert.Equal(t, "30", threads[1].ID)
}

func TestReviewThreads_OldSideConversationsOfOneFileAreSeparateThreads(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {
		codeNote(1, "a.go", 0, 4, "2026-01-01T00:00:00Z", "first old", nil),
		codeNote(2, "a.go", 0, 9, "2026-01-01T00:00:01Z", "second old", nil),
		codeNote(3, "a.go", 0, 4, "2026-01-01T00:00:02Z", "reply to the first", nil),
		codeNote(4, "a.go", nil, 9, "2026-01-01T00:00:03Z", "reply to the second", nil),
	}})

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, threads, 2, "a position of 0 on the new side does not join the old side conversations of a file")
	assert.Equal(t, []string{"first old", "reply to the first"}, textsOf(threads[0]))
	assert.Equal(t, 4, threads[0].Line)
	assert.Equal(t, []string{"second old", "reply to the second"}, textsOf(threads[1]))
	assert.Equal(t, 9, threads[1].Line)
}

func TestReviewThreads_TheRootIsTheFirstCommentByTimeEvenWhenItsIdIsTheHigherOne(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {
		codeNote(3, "a.go", 5, nil, "2026-01-02T00:00:00Z", "reply with the lower id", nil),
		codeNote(8, "a.go", 5, nil, "2026-01-01T00:00:00Z", "root with the higher id", bob),
		codeNote(22, "b.go", 1, nil, "2026-01-01T00:00:00Z", "same time, higher id", nil),
		codeNote(21, "b.go", 1, nil, "2026-01-01T00:00:00Z", "same time, lower id", nil),
	}})

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, threads, 2)
	assert.Equal(t, "8", threads[0].ID, "the earlier time decides, not the lower id")
	assert.Equal(t, []string{"root with the higher id", "reply with the lower id"}, textsOf(threads[0]))
	assert.True(t, threads[0].Resolved, "the resolver of the root decides")
	assert.Equal(t, "21", threads[1].ID, "the id decides among comments of one time")
}

func TestReviewThreads_ACommentWithNeitherPositionIsAFileLevelThreadOfLineZero(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {
		codeNote(1, "a.go", nil, nil, "2026-01-01T00:00:00Z", "file level", nil),
		codeNote(2, "a.go", 5, nil, "2026-01-01T00:00:01Z", "line five", nil),
		codeNote(3, "a.go", nil, nil, "2026-01-01T00:00:02Z", "file level reply", nil),
		codeNote(4, "a.go", 0, 0, "2026-01-01T00:00:03Z", "zero positions", nil),
	}})

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, threads, 2, "the file-level comments of one file join one thread, and the line five comment stays apart")
	assert.Equal(t, []string{"file level", "file level reply", "zero positions"}, textsOf(threads[0]))
	assert.Equal(t, 0, threads[0].Line)
	assert.Equal(t, "a.go", threads[0].Path)
	assert.Equal(t, 5, threads[1].Line)
}

func TestReviewThreads_ANewSideAndAnOldSideCommentOfTheSameNumberAreSeparateThreads(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {
		codeNote(1, "a.go", 5, nil, "2026-01-01T00:00:00Z", "new side", nil),
		codeNote(2, "a.go", nil, 5, "2026-01-01T00:00:01Z", "old side", nil),
	}})

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, threads, 2)
	assert.Equal(t, []string{"new side"}, textsOf(threads[0]))
	assert.Equal(t, []string{"old side"}, textsOf(threads[1]))
}

func TestReviewThreads_TheSameLineInTwoReviewsIsTwoThreads(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t"), review(2, "bob", "COMMENT", "t")}, map[string][]obj{
		"1": {codeNote(1, "a.go", 5, nil, "2026-01-01T00:00:00Z", "in review one", nil)},
		"2": {codeNote(2, "a.go", 5, nil, "2026-01-02T00:00:00Z", "in review two", bob)},
	})

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, threads, 2)
	assert.False(t, threads[0].Resolved)
	assert.True(t, threads[1].Resolved)
}

func TestReviewThreads_RepliesCarryNoResolverAndTheRootDecides(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {
		codeNote(1, "a.go", 5, nil, "2026-01-01T00:00:00Z", "root, resolved", bob),
		codeNote(2, "a.go", 5, nil, "2026-01-01T00:00:01Z", "reply with no resolver", nil),
		codeNote(3, "b.go", 7, nil, "2026-01-01T00:00:00Z", "root, open", nil),
		codeNote(4, "b.go", 7, nil, "2026-01-01T00:00:01Z", "reply with a resolver", bob),
	}})

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, threads, 2)
	assert.True(t, threads[0].Resolved, "a resolver on the root resolves the thread, and a reply with none does not reopen it")
	assert.False(t, threads[1].Resolved, "a resolver on a reply does not resolve the thread")
}

func TestUnresolvedThreads_AReplyOfAResolvedConversationIsNotAnOpenThread(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {
		codeNote(1, "a.go", 5, nil, "2026-01-01T00:00:00Z", "root", bob),
		codeNote(2, "a.go", 5, nil, "2026-01-01T00:00:01Z", "reply", nil),
		codeNote(3, "b.go", 1, nil, "2026-01-01T00:00:00Z", "open", nil),
	}})

	open, err := f.UnresolvedThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, "b.go:1 ann https://git.example/o/n/pulls/5#issuecomment-3", open[0].Where())
}

func TestReviewThreads_AMissingTimeSortsFirstAndAnUnreadableTimeIsRefused(t *testing.T) {
	t.Parallel()

	f := reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {
		codeNote(9, "a.go", 5, nil, "2026-01-01T00:00:00Z", "dated", nil),
		codeNote(7, "a.go", 5, nil, "", "undated", nil),
	}})

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)
	require.Len(t, threads, 1)
	assert.Equal(t, "7", threads[0].ID, "a comment with no time sorts first")

	f = reviewServer(t, []obj{review(1, "ann", "COMMENT", "t")}, map[string][]obj{"1": {codeNote(1, "a.go", 5, nil, "yesterday", "x", nil)}})

	_, err = f.ReviewThreads(t.Context(), 5)
	require.ErrorContains(t, err, "cannot read the time of a review comment")
}

func TestReviewThreads_MoreThanOneHundredThreadsAreRefusedAndNeverCut(t *testing.T) {
	t.Parallel()

	f := manyServer(t, 101)

	_, err := f.ReviewThreads(t.Context(), 5)
	require.ErrorContains(t, err, "it has 101 threads, more than 100")

	f = manyServer(t, 100)

	threads, err := f.ReviewThreads(t.Context(), 5)
	require.NoError(t, err)
	assert.Len(t, threads, 100)
}

// manyServer serves pull request 5 with one review that holds n open comments, each on a line of its own, in pages of the size that the forge asks for.
func manyServer(t *testing.T, n int) *Forge {
	t.Helper()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/5/reviews"] = jsonOf([]obj{review(1, "ann", "COMMENT", "t")})
	routes["GET "+apiRoot+"pulls/5/reviews/1/comments"] = paged(lines(n))

	_, f := serve(t, routes)

	return f
}

// lines are n open comments, each on a line of its own.
func lines(n int) []obj {
	rows := make([]obj, n)
	for i := range rows {
		rows[i] = codeNote(i+1, "a.go", i+1, nil, "2026-01-01T00:00:00Z", "x", nil)
	}

	return rows
}

// paged serves the rows page by page, as the page and limit of the query ask.
func paged(rows []obj) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, limit := queryNumber(r, "page"), queryNumber(r, "limit")
		start := min((page-1)*limit, len(rows))

		jsonOf(rows[start:min(start+limit, len(rows))])(w, r)
	}
}

// queryNumber is the number in a query parameter of the request, or 0 when the parameter is no number.
func queryNumber(r *http.Request, key string) int {
	number, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil {
		return 0
	}

	return number
}

// threadFake is a fake instance of the conformance suite. Pull request 7 holds an open thread with a reply and a resolved thread, and the route of the resolve marks the open one.
// ManyThreadsPull holds 101 threads.
func threadFake(t *testing.T) *Forge {
	t.Helper()

	var (
		mu       sync.Mutex
		resolved bool
	)

	get, seven, many := "GET "+apiRoot+"pulls/", strconv.Itoa(forgetest.Seven), strconv.Itoa(forgetest.ManyThreadsPull)

	routes := map[string]http.HandlerFunc{}
	routes[get+seven+"/reviews"] = jsonOf([]obj{review(1, "ann", "COMMENT", "t")})
	routes[get+many+"/reviews"] = jsonOf([]obj{review(1, "ann", "COMMENT", "t")})
	routes[get+many+"/reviews/1/comments"] = paged(lines(101))
	routes[get+seven+"/reviews/1/comments"] = func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		var root any
		if resolved {
			root = bob
		}

		jsonOf([]obj{
			codeNote(101, forgetest.ThreadPath, forgetest.ThreadLine, nil, "2026-01-01T00:00:00Z", forgetest.ThreadOpenText, root),
			codeNote(102, "b.go", 1, nil, "2026-01-01T00:00:00Z", forgetest.ThreadDoneText, bob),
			codeNote(103, forgetest.ThreadPath, forgetest.ThreadLine, nil, "2026-01-01T00:00:01Z", forgetest.ThreadReplyText, nil),
		})(w, r)
	}
	routes["POST "+apiRoot+"pulls/comments/101/resolve"] = func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		resolved = true

		jsonOf(obj{"id": 101, "resolver": bob})(w, r)
	}
	routes["POST "+apiRoot+"pulls/comments/102/resolve"] = answer(http.StatusInternalServerError, `{"message": "a resolved thread is never sent"}`)

	_, f := serve(t, routes)

	return f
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

			run(t, threadFake(t))
		})
	}

	t.Run("fails", func(t *testing.T) {
		t.Parallel()

		_, f := serve(t, brokenRoutes())

		forgetest.CheckThreadsFail(t, f)
	})
}

// resolveServer is an instance that serves one review of pull request 5 with the comments, and answers the resolve route of comment 101 with the handler.
func resolveServer(t *testing.T, comments http.HandlerFunc, resolve http.HandlerFunc) (*instance, *Forge) {
	t.Helper()

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls/5/reviews"] = jsonOf([]obj{review(1, "ann", "COMMENT", "t")})
	routes["GET "+apiRoot+"pulls/5/reviews/1/comments"] = comments
	routes["POST "+apiRoot+"pulls/comments/101/resolve"] = resolve

	return serve(t, routes)
}

// openRoot is the one thread of the pull request that nobody resolved.
func openRoot() http.HandlerFunc {
	return jsonOf([]obj{codeNote(101, "a.go", 3, nil, "2026-01-01T00:00:00Z", "fix", nil)})
}

func posts(inst *instance) int {
	count := 0

	for _, one := range inst.requests() {
		if one.method == http.MethodPost {
			count++
		}
	}

	return count
}

func TestResolveThread_ResolvesAnOpenThreadThroughTheRouteOfItsRootComment(t *testing.T) {
	t.Parallel()

	inst, f := resolveServer(t, openRoot(), jsonOf(obj{"id": 101, "resolver": bob}))

	changed, err := f.ResolveThread(t.Context(), 5, "101")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, apiRoot+"pulls/comments/101/resolve", inst.last(t).path)
}

func TestResolveThread_AThreadThatIsResolvedAlreadyWritesNothing(t *testing.T) {
	t.Parallel()

	inst, f := resolveServer(t, jsonOf([]obj{codeNote(101, "a.go", 3, nil, "2026-01-01T00:00:00Z", "fix", bob)}), jsonOf(obj{}))

	changed, err := f.ResolveThread(t.Context(), 5, "101")
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Zero(t, posts(inst))
}

func TestResolveThread_AnIdThatIsNoThreadIsRefusedBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	inst, f := resolveServer(t, openRoot(), jsonOf(obj{}))

	_, err := f.ResolveThread(t.Context(), 5, "999")
	require.ErrorContains(t, err, "pull request 5 has no review thread 999")
	assert.Zero(t, posts(inst))

	_, f = serve(t, nil)

	_, err = f.ResolveThread(t.Context(), 5, "101")
	require.Error(t, err, "a failed read of the threads is an error")
}

func TestResolveThread_AnAnswerWhoseIdIsNotTheThreadIsRefused(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		answer http.HandlerFunc
	}{
		{"another_comment", jsonOf(obj{"id": 999, "resolver": bob})},
		{"no_resolver", jsonOf(obj{"id": 101, "resolver": nil})},
		{"not_an_object", jsonOf([]obj{})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, f := resolveServer(t, openRoot(), tt.answer)

			changed, err := f.ResolveThread(t.Context(), 5, "101")
			require.Error(t, err)
			assert.False(t, changed)

			if tt.name != "not_an_object" {
				assert.ErrorContains(t, err, "the thread is not known to be resolved")
			}
		})
	}
}

func TestResolveThread_AForbiddenAnswerIsARefusalAndNotNoCapability(t *testing.T) {
	t.Parallel()

	_, f := resolveServer(t, openRoot(), answer(http.StatusForbidden, `{"message": "no"}`))

	_, err := f.ResolveThread(t.Context(), 5, "101")
	require.ErrorContains(t, err, "the account has no permission to resolve it")
	assert.NotErrorIs(t, err, forge.ErrNoCapability)
}

func TestResolveThread_AnAnswerOf422NamesThatTheCommentIsNoCodeComment(t *testing.T) {
	t.Parallel()

	_, f := resolveServer(t, openRoot(), answer(http.StatusUnprocessableEntity, `{"message": "no"}`))

	_, err := f.ResolveThread(t.Context(), 5, "101")
	require.ErrorContains(t, err, "the comment is no code comment")
	assert.NotErrorIs(t, err, forge.ErrNoCapability)
}

func TestResolveThread_AnyOtherFailureNamesTheThreadAndThePullRequest(t *testing.T) {
	t.Parallel()

	_, f := resolveServer(t, openRoot(), answer(http.StatusInternalServerError, `{"message": "boom"}`))

	_, err := f.ResolveThread(t.Context(), 5, "101")
	require.ErrorContains(t, err, "cannot resolve thread 101 of pull request 5")
}

func TestResolveThread_ARouteThatTheInstanceLacksIsNoCapability(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			t.Parallel()

			_, f := resolveServer(t, openRoot(), answer(status, `{"message": "no route"}`))

			_, err := f.ResolveThread(t.Context(), 5, "101")
			require.ErrorIs(t, err, forge.ErrNoCapability, "the thread is still there, so the route is what is missing")
		})
	}
}

func TestResolveThread_AThreadThatIsGoneAfterTheReadIsNoMissingRoute(t *testing.T) {
	t.Parallel()

	var reads atomic.Int32

	comments := func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) == 1 {
			openRoot()(w, r)

			return
		}

		jsonOf([]obj{})(w, r)
	}
	_, f := resolveServer(t, comments, answer(http.StatusNotFound, `{"message": "gone"}`))

	_, err := f.ResolveThread(t.Context(), 5, "101")
	require.ErrorContains(t, err, "the thread no longer exists")
	assert.NotErrorIs(t, err, forge.ErrNoCapability)
}
