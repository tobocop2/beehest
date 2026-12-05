package skypilot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/model"
)

func TestDecodeQueue_ReadsTheObjectThatFollowsTheTextOfAClusterThatIsNotUp(t *testing.T) {
	t.Parallel()

	text := "Failed to get the job queue for cluster 'lane-host'.\n  ClusterNotUpError: cluster lane-host is not up\n{}\n"

	answer, err := decodeQueue(text)

	require.NoError(t, err)
	assert.Empty(t, answer, "the answer has no key for the cluster")
}

func TestValueOf_StartsTheValueAtTheFirstLineThatOpensIt(t *testing.T) {
	t.Parallel()

	lead, value, found := valueOf("note\n[]\n[{\"name\": \"a\"}]\n", "[")

	assert.True(t, found)
	assert.Equal(t, "note", lead)
	assert.Equal(t, "[]\n[{\"name\": \"a\"}]", value)
}

func TestValueOf_HasNoLeadWhenTheTextOpensTheValueOrHoldsNoLineThatDoes(t *testing.T) {
	t.Parallel()

	lead, value, found := valueOf("  [1]\n", "[")
	assert.True(t, found)
	assert.Empty(t, lead)
	assert.Equal(t, "[1]", value)

	lead, value, found = valueOf("note [1]", "[")
	assert.False(t, found, "an opener inside a line does not open the value")
	assert.Empty(t, lead)
	assert.Equal(t, "note [1]", value)
}

func TestDecodeQueue_ReadsTheJobsOfEachCluster(t *testing.T) {
	t.Parallel()

	answer, err := decodeQueue("\n" + queueWith("JobStatus.RUNNING") + "\n")

	require.NoError(t, err)
	require.Len(t, answer["lane-host"], 1)
	assert.Equal(t, int64(7), *answer["lane-host"][0].JobID)
	assert.Equal(t, "gate-n", *answer["lane-host"][0].Name)
	assert.Equal(t, "~/sky_logs/job-7", answer["lane-host"][0].LogPath)
}

func TestDecodeQueue_RefusesWhatIsNotAnObjectOfJobLists(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"empty":                   "",
		"text only":               "Failed to get the job queue",
		"text and no object":      "Failed\n  indented",
		"a list":                  `[{"job_id": 1}]`,
		"null":                    "null",
		"a broken object":         `{"lane-host": [`,
		"a record with no id":     `{"lane-host": [{"job_name": "a", "status": "RUNNING"}]}`,
		"a record with no name":   `{"lane-host": [{"job_id": 1, "status": "RUNNING"}]}`,
		"a record with no status": `{"lane-host": [{"job_id": 1, "job_name": "a"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := decodeQueue(text)

			require.ErrorIs(t, err, errQueueAnswer)
		})
	}
}

func TestQueueState_MapsEveryStatusOfTheSkyQueueAndRefusesTheRest(t *testing.T) {
	t.Parallel()

	for status, want := range map[string]model.JobState{
		"INIT":                         model.JobPending,
		"PENDING":                      model.JobPending,
		"SETTING_UP":                   model.JobPending,
		"RUNNING":                      model.JobRunning,
		"JobStatus.RUNNING":            model.JobRunning,
		"SUCCEEDED":                    model.JobSucceeded,
		"FAILED":                       model.JobFailed,
		"FAILED_SETUP":                 model.JobFailed,
		"FAILED_DRIVER":                model.JobFailed,
		jobCancelStatus:                model.JobCanceled,
		"JobStatus." + jobCancelStatus: model.JobCanceled,
	} {
		got, err := queueState(status)

		require.NoError(t, err, status)
		assert.Equal(t, want, got, status)
	}

	for _, status := range []string{"", "WEIRD", "running", "TIMEOUT"} {
		got, err := queueState(status)

		require.ErrorIs(t, err, errQueueState, status)
		assert.Equal(t, model.JobUnknown, got, status)
	}
}

func TestEnded_NamesTheStatesOfAJobThatNoLongerRuns(t *testing.T) {
	t.Parallel()

	for _, state := range []model.JobState{model.JobSucceeded, model.JobFailed, model.JobCanceled} {
		assert.True(t, ended(state), state)
	}

	for _, state := range []model.JobState{model.JobPending, model.JobRunning, model.JobDied, model.JobUnknown} {
		assert.False(t, ended(state), state)
	}
}

func TestParseJobID_ReadsTheIdThatSubmitReturnsAndRefusesAnyOtherText(t *testing.T) {
	t.Parallel()

	job, err := parseJobID("h-1.a:12-AB3")

	require.NoError(t, err)
	assert.Equal(t, jobwait.Job{ID: "h-1.a:12", Nonce: "AB3"}, job)

	hash, number := launchAndNumber(job)
	assert.Equal(t, "h-1.a", hash)
	assert.Equal(t, "12", number)

	withFolder, err := parseJobID(model.JobID(jobwait.Job{ID: "h1:7", Nonce: "n", Folder: "/home/lane/clone"}.String()))
	require.NoError(t, err)
	assert.Equal(t, "/home/lane/clone", withFolder.Folder)

	for _, text := range []string{"", "7", "7-n", "h1:7", "h1:x-n", ":7-n", "h1:7-n x", "h1:7-n;rm", "-h:7-n", "h1:7-"} {
		_, err = parseJobID(model.JobID(text))

		require.ErrorIs(t, err, errBadJobID, text)
	}

	_, err = parseJobID("h1:7-n~not-base64!")

	require.ErrorIs(t, err, jobwait.ErrBadFolder)
}
