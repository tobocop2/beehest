package skypilot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

const (
	upList     = `[{"name": "lane-host", "status": "UP", "cluster_hash": "h1"}, {"name": "other", "status": "UP", "cluster_hash": "h9"}]`
	lostJobID  = model.JobID("h1:7-n")
	queueEmpty = `{"lane-host": []}`
)

// queueWith is the answer of `sky queue -o json` with job number 7 in the status.
func queueWith(status string) string {
	return `{"lane-host": [{"job_id": 7, "job_name": "gate-n", "status": "` + status + `", "log_path": "~/sky_logs/job-7"}]}`
}

func TestHost_ALostJobOnAClusterThatSkyAnswersAnEmptyListForIsProvedGone(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newHost(t, hostConfig(placement()))
	sky.Plan(`[]`, "status")

	proof, err := h.LostProof(t.Context(), lostJobID)

	require.NoError(t, err)
	assert.Equal(t, model.LostGone, proof.Kind, "the named call answers an empty list for a cluster that is gone")
	assert.Contains(t, proof.Note, clusterName)
	assert.True(t, sky.Called("status", "-r", "-o", "json", clusterName), "the call names the cluster: an unnamed call lists only the clusters of the current user")
	assert.False(t, sky.Called("queue"), "the queue is not asked about a cluster that is gone")
	assert.Empty(t, ssh.Calls, "nothing is sent to a machine that is gone")
}

func TestHost_ALostJobOnAClusterThatCameBackWithAnotherLaunchIsProvedGoneAndNothingIsCanceled(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(placement()))
	sky.Plan(`[{"name": "lane-host", "status": "UP", "cluster_hash": "h2"}]`, "status")
	sky.Plan(queueWith("RUNNING"), "queue")

	proof, err := h.LostProof(t.Context(), lostJobID)

	require.NoError(t, err)
	assert.Equal(t, model.LostGone, proof.Kind, "the job ended with the first cluster")
	assert.False(t, sky.Called("cancel"), "number 7 on the new cluster is the job of another run")
	assert.False(t, sky.Called("queue"), "the queue of the new cluster says nothing about the job")
}

func TestHost_ALostJobOnTheSameClusterIsCanceledAndThenReadFromTheQueue(t *testing.T) {
	t.Parallel()

	for status, kind := range map[string]string{jobCancelStatus: model.LostEnded, "SUCCEEDED": model.LostEnded, "FAILED": model.LostEnded, "RUNNING": "", "PENDING": ""} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()

			h, sky, _ := newHost(t, hostConfig(placement()))
			sky.Plan(upList, "status")
			sky.Plan(queueWith(status), "queue")
			sky.Plan("", "cancel")

			proof, err := h.LostProof(t.Context(), lostJobID)

			require.NoError(t, err)
			assert.Equal(t, kind, proof.Kind)
			assert.True(t, sky.Called("cancel", clusterName, "7", "-y"), "the proof stops the job first")
			assert.Equal(t, []string{"status", "cancel", "queue"}, firstWords(sky), "the state is read after the stop")
		})
	}
}

func firstWords(sky *proctest.Scripted) []string {
	words := make([]string, 0, len(sky.Calls))
	for _, call := range sky.Calls {
		words = append(words, call[0])
	}

	return words
}

func TestHost_ALostJobHasNoProofWhenTheQueueGivesNoFinalState(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		plan func(sky *proctest.Scripted)
		note string
	}{
		"the job is not in the queue": {func(sky *proctest.Scripted) { sky.Plan(queueEmpty, "queue") }, "holds no record"},
		"the queue cannot be read":    {func(sky *proctest.Scripted) { sky.PlanFail("ssh: refused", "queue") }, "cannot be read"},
		"the status is not known":     {func(sky *proctest.Scripted) { sky.Plan(queueWith("WEIRD"), "queue") }, "cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, _ := newHost(t, hostConfig(placement()))
			sky.Plan(upList, "status")
			sky.Plan("", "cancel")
			tc.plan(sky)

			proof, err := h.LostProof(t.Context(), lostJobID)

			require.NoError(t, err, "no proof is not an error")
			assert.Empty(t, proof.Kind)
			assert.Contains(t, proof.Note, tc.note)
			assert.Contains(t, proof.Note, "may still run")
			assert.Contains(t, proof.Note, "cancel it again with `sky cancel ")
		})
	}
}

func TestHost_AnAnswerThatListsOtherClustersAndNotThisOneIsNoProofOfALostJob(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(placement()))
	sky.Plan(`[{"name": "other", "status": "UP"}]`, "status")

	proof, err := h.LostProof(t.Context(), lostJobID)

	require.NoError(t, err)
	assert.Empty(t, proof.Kind, "a list that does not hold the cluster is not an answer for its name: the cluster can belong to another user")
	assert.Contains(t, proof.Note, "other clusters")
	assert.False(t, sky.Called("queue"))
}

func TestHost_ALostJobHasNoProofWhenSkyCannotBeReadOrTheClusterIsNotUp(t *testing.T) {
	t.Parallel()

	row := func(status string) string {
		return `[{"name": "lane-host", "status": "` + status + `", "cluster_hash": "h1"}]`
	}

	for name, tc := range map[string]struct {
		plan func(sky *proctest.Scripted)
		note string
	}{
		"sky cannot be reached":   {func(sky *proctest.Scripted) { sky.PlanFail("sky: no api server", "status") }, "cannot be read"},
		"sky answers an odd text": {func(sky *proctest.Scripted) { sky.Plan("not a list", "status") }, "cannot be read"},
		"sky answers null":        {func(sky *proctest.Scripted) { sky.Plan("null", "status") }, "cannot be read"},
		"sky has no answer":       {func(*proctest.Scripted) {}, "cannot be read"},
		"the cluster is starting": {func(sky *proctest.Scripted) { sky.Plan(row("INIT"), "status") }, "is not up"},
		"the cluster is stopped":  {func(sky *proctest.Scripted) { sky.Plan(row("STOPPED"), "status") }, "is not up"},
		"the cluster is stopping": {func(sky *proctest.Scripted) { sky.Plan(row("AUTOSTOPPING"), "status") }, "is not up"},
		"the cluster has no hash": {func(sky *proctest.Scripted) { sky.Plan(`[{"name": "lane-host", "status": "UP"}]`, "status") }, "launch of the cluster cannot be read"},
		"the hash is not a plain word": {func(sky *proctest.Scripted) {
			sky.Plan(`[{"name": "lane-host", "status": "UP", "cluster_hash": "a b"}]`, "status")
		}, "launch of the cluster cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, _ := newHost(t, hostConfig(placement()))
			tc.plan(sky)
			sky.Plan(queueWith(jobCancelStatus), "queue")

			proof, err := h.LostProof(t.Context(), lostJobID)

			require.NoError(t, err, "no proof is not an error")
			assert.Empty(t, proof.Kind, "a read that failed is no proof")
			assert.Contains(t, proof.Note, tc.note)
			assert.Contains(t, proof.Note, "may still run")
			assert.Contains(t, proof.Note, "cancel it again with `sky cancel ")
			assert.False(t, sky.Called("queue"), "the queue is not asked while the state of the cluster is unknown")
		})
	}
}

func TestHost_ALostJobWithAnIdThatSubmitDidNotReturnIsAnError(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(placement()))

	_, err := h.LostProof(t.Context(), "7")

	require.ErrorIs(t, err, errBadJobID)
	assert.Empty(t, sky.Calls, "no sky call runs for a text that is no job id")
}

func TestStatus_NamesTheClusterInTheSkyCallSoAClusterOfAnotherUserIsListed(t *testing.T) {
	t.Parallel()

	h, sky, _ := newHost(t, hostConfig(placement()))
	sky.Plan(`[]`, "status")

	status, err := h.Status(t.Context())

	require.NoError(t, err)
	assert.Equal(t, model.HostAbsent, status.State)
	assert.True(t, sky.Called("status", "-r", "-o", "json", clusterName), "an unnamed call lists only the clusters of the current user")
}
