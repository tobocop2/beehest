package gitlab_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestPRView_WritesTheStateAndTheMergeableWordsOfTheCallers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, read, state, mergeable string
	}{
		{"opened with no conflict", `{"state":"opened","detailed_merge_status":"mergeable"}`, "OPEN", "MERGEABLE"},
		{"locked is open", `{"state":"locked","detailed_merge_status":"mergeable"}`, "OPEN", "MERGEABLE"},
		{"merged", `{"state":"merged","detailed_merge_status":"mergeable"}`, "MERGED", "MERGEABLE"},
		{"closed", `{"state":"closed","detailed_merge_status":"mergeable"}`, "CLOSED", "MERGEABLE"},
		{"a conflict", `{"state":"opened","has_conflicts":true,"detailed_merge_status":"conflict"}`, "OPEN", "CONFLICTING"},
		{"a check in progress", `{"state":"opened","detailed_merge_status":"checking"}`, "OPEN", "UNKNOWN"},
		{"a check not started", `{"state":"opened","detailed_merge_status":"unchecked"}`, "OPEN", "UNKNOWN"},
		{"a check being prepared", `{"state":"opened","detailed_merge_status":"preparing"}`, "OPEN", "UNKNOWN"},
		{"no merge status", `{"state":"opened"}`, "OPEN", "UNKNOWN"},
		{"a block by a rule is no conflict", `{"state":"opened","detailed_merge_status":"not_approved"}`, "OPEN", "MERGEABLE"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(tc.read, mrSeven)

			got, err := newForge(t, run).PRView(t.Context(), 7, "state", "mergeable")
			require.NoError(t, err)
			require.NotNil(t, got.State)
			require.NotNil(t, got.Mergeable)
			assert.Equal(t, tc.state, *got.State)
			assert.Equal(t, tc.mergeable, *got.Mergeable)
		})
	}
}

func TestPRView_AStateThatGitLabHasNotNamedIsNull(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"state":"odd"}`, mrSeven)

	got, err := newForge(t, run).PRView(t.Context(), 7, "state")
	require.NoError(t, err)
	assert.Nil(t, got.State)
}

func TestPRList_TranslatesEachFlagToTheQueryOfGitLab(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`[]`, listPath)

	args := []string{"--head", "feat", "--base", "main", "--author", "alice", "--search", "adapters in:title,body", "--state", "merged", "--json", "number,title"}

	got, err := newForge(t, run).PRList(t.Context(), 10, args...)
	require.NoError(t, err)
	assert.Equal(t, []model.PullRequest{}, got)

	path := run.Calls[0][1]
	for _, want := range []string{"source_branch=feat", "target_branch=main", "author_username=alice", "search=adapters", "in=title%2Cdescription"} {
		assert.Contains(t, path, want)
	}

	assert.Equal(t, "merged", queryOf(t, path).Get("state"))

	assert.NotContains(t, path, "in%3Atitle", "the search tail is cut off")
}

func TestPRList_StatesOpenAndClosedAreTranslated(t *testing.T) {
	t.Parallel()

	for state, want := range map[string]string{"open": "opened", "closed": "closed", "all": "all", "merged": "merged"} {
		run := &fakeGlab{}
		run.on(`[]`, listPath)

		_, err := newForge(t, run).PRList(t.Context(), 10, "--state", state, "--json", "number")
		require.NoError(t, err)
		assert.Equal(t, want, queryOf(t, run.Calls[0][1]).Get("state"))
	}
}

// queryOf parses the query of a path that glab api gets.
func queryOf(t *testing.T, path string) url.Values {
	t.Helper()

	_, query, found := strings.Cut(path, "?")
	require.True(t, found, path)

	values, err := url.ParseQuery(query)
	require.NoError(t, err)

	return values
}

func TestPRList_RefusesAnArgumentThatItCannotTranslate(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, message string
		args          []string
	}{
		{"a flag with no value", "has no value", []string{"--json", "number", "--head"}},
		{"a state that GitLab lacks", `the state "draft"`, []string{"--state", "draft", "--json", "number"}},
		{"no --json", "must name the fields with --json", []string{"--state", "open"}},
		{"a field GitLab cannot give", `"statusCheckRollup"`, []string{"--json", "number,statusCheckRollup"}},
		{"a field that needs a call for each pull request", "one call for each pull request", []string{"--json", "number,reviews"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}

			_, err := newForge(t, run).PRList(t.Context(), 10, tc.args...)
			require.ErrorContains(t, err, tc.message)
			assert.Empty(t, run.Calls)
		})
	}
}
