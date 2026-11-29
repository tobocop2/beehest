package gitlab_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// projectOnly names the read of the project itself, and no route below it.
const projectOnly = projectRead + " --hostname"

const (
	openMRs    = "/merge_requests?state=opened"
	checksPath = "merge_requests/3/status_checks"
)

func statusOf(state model.StatusState) model.CommitStatus {
	return model.CommitStatus{SHA: commitA, Context: "build", State: state}
}

// answeringRun has one open merge request, 3, whose head is the commit, and one, 4, whose head is not.
func answeringRun() *fakeGlab {
	run := &fakeGlab{}
	run.on(`[{"iid":3,"sha":"`+commitA+`"},{"iid":4,"sha":"fedcba"}]`, "commits/"+commitA+openMRs)
	run.on(`[{"id":5,"name":"lint"},{"id":6,"name":"build"}]`, checksPath)
	run.on(`{}`, "status_check_responses")

	return run
}

func TestPostStatus_AnswersTheCheckOfTheContextOnTheMergeRequestAtTheCommit(t *testing.T) {
	t.Parallel()

	cases := map[model.StatusState]string{
		model.StatusSuccess: "status=passed",
		model.StatusFailure: "status=failed",
		model.StatusError:   "status=failed",
		model.StatusPending: "status=pending",
	}

	for state, word := range cases {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()

			run := answeringRun()
			require.NoError(t, newForge(t, run).PostStatus(t.Context(), statusOf(state)))

			posts := 0

			for _, call := range run.Calls {
				if joined := strings.Join(call, " "); strings.Contains(joined, "status_check_responses") {
					posts++

					assert.Contains(t, joined, "merge_requests/3/status_check_responses")
					assert.Contains(t, joined, "--method POST")
					assert.Contains(t, joined, "sha="+commitA)
					assert.Contains(t, joined, "external_status_check_id=6")
					assert.Contains(t, joined, word)
				}
			}

			assert.Equal(t, 1, posts, "one answer, for the merge request at the commit only")
		})
	}
}

func TestPostStatus_RefusesWhatItCannotAnswerBeforeGlabRuns(t *testing.T) {
	t.Parallel()

	cases := map[string]model.CommitStatus{
		"a short commit":     {SHA: "abc", Context: "build", State: model.StatusSuccess},
		"no context":         {SHA: commitA, State: model.StatusSuccess},
		"a state of no word": statusOf(model.StatusState("weird")),
	}

	for name, status := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			require.ErrorContains(t, newForge(t, run).PostStatus(t.Context(), status), "cannot post the status")
			assert.Empty(t, run.Calls)
		})
	}
}

func TestPostStatus_RefusesWhenNoOpenMergeRequestHasTheCommitAsItsHead(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`[{"iid":4,"sha":"fedcba"}]`, openMRs)

	require.ErrorContains(t, newForge(t, run).PostStatus(t.Context(), statusOf(model.StatusSuccess)), "head of no open pull request")
}

func TestPostStatus_AFailedReadOrWriteIsAnError(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, failing, message string }{
		{"the merge requests of the commit", openMRs, "cannot read the merge requests of commit"},
		{"the status checks", checksPath, "cannot read the status checks of pull request 3"},
		{"the answer", "status_check_responses", "cannot post the status build on pull request 3"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := answeringRun()
			run.fail("glab: 500 Server Error", tc.failing)

			require.ErrorContains(t, newForge(t, run).PostStatus(t.Context(), statusOf(model.StatusSuccess)), tc.message)
		})
	}
}

func TestPostStatus_RefusesWhenTheMergeRequestHasNoCheckOfThatName(t *testing.T) {
	t.Parallel()

	run := answeringRun()
	run.on(`[{"id":5,"name":"lint"}]`, checksPath)

	err := newForge(t, run).PostStatus(t.Context(), statusOf(model.StatusSuccess))
	require.ErrorContains(t, err, "has no status check named build")
}

func TestProbe_StatusesAreAnErrorWhenTheProjectCannotBeRead(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail("glab: 404 Not Found", projectOnly)

	err := newForge(t, run).Probe(t.Context(), forge.AbilityStatuses)
	require.ErrorContains(t, err, "cannot read the project")
	assert.NotErrorIs(t, err, forge.ErrNoCapability)
}
