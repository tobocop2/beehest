package skypilot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

const upList = `[{"name": "lane-host", "status": "UP"}, {"name": "other", "status": "UP"}]`

func TestHost_ALostJobOnAClusterThatSkyAnswersAnEmptyListForIsProvedGone(t *testing.T) {
	t.Parallel()

	h, queue, sky, ssh := newHost(t, hostConfig(placement()))
	sky.Plan(`[]`, "status")

	proof, err := h.LostProof(t.Context(), "1")

	require.NoError(t, err)
	assert.Equal(t, model.LostGone, proof.Kind, "the named call answers an empty list for a cluster that is gone")
	assert.Contains(t, proof.Note, clusterName)
	assert.True(t, sky.Called("status", "-r", "-o", "json", clusterName), "the call names the cluster: an unnamed call lists only the clusters of the current user")
	assert.Zero(t, queue.lostCalls, "the queue is not asked about a machine that is gone")
	assert.Empty(t, ssh.Calls, "nothing is sent to a machine that is gone")
}

func TestHost_ALostJobOnAClusterThatIsUpIsProvedByTheQueueAndNotBySky(t *testing.T) {
	t.Parallel()

	h, queue, sky, _ := newHost(t, hostConfig(placement()))
	sky.Plan(upList, "status")
	queue.lost = model.LostProof{Kind: model.LostEnded, Note: "queue note"}

	proof, err := h.LostProof(t.Context(), "7")

	require.NoError(t, err)
	assert.Equal(t, queue.lost, proof, "an up cluster gives the proof of the queue")
	assert.Equal(t, 1, queue.lostCalls)
	assert.Equal(t, model.JobID("7"), queue.lostID, "the queue reads the job that was lost")

	queue.lost = model.LostProof{Note: "still runs"}

	proof, err = h.LostProof(t.Context(), "7")

	require.NoError(t, err)
	assert.Empty(t, proof.Kind, "a queue that gives no proof leaves the job unproven: an up cluster is no proof")
	assert.Equal(t, "still runs", proof.Note)
}

func TestHost_AnAnswerThatListsOtherClustersAndNotThisOneIsNoProofOfALostJob(t *testing.T) {
	t.Parallel()

	h, queue, sky, _ := newHost(t, hostConfig(placement()))
	sky.Plan(`[{"name": "other", "status": "UP"}]`, "status")

	proof, err := h.LostProof(t.Context(), "1")

	require.NoError(t, err)
	assert.Empty(t, proof.Kind, "a list that does not hold the cluster is not an answer for its name: the cluster can belong to another user")
	assert.Contains(t, proof.Note, "other clusters")
	assert.Zero(t, queue.lostCalls)
}

func TestHost_ALostJobHasNoProofWhenSkyCannotBeReadOrTheClusterIsNotUp(t *testing.T) {
	t.Parallel()

	row := func(status string) string { return `[{"name": "lane-host", "status": "` + status + `"}]` }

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
		"the cluster is pending":  {func(sky *proctest.Scripted) { sky.Plan(row("PENDING"), "status") }, "is not up"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, queue, sky, _ := newHost(t, hostConfig(placement()))
			queue.lost = model.LostProof{Kind: model.LostEnded, Note: "the queue would prove it"}

			tc.plan(sky)

			proof, err := h.LostProof(t.Context(), "1")

			require.NoError(t, err, "no proof is not an error")
			assert.Empty(t, proof.Kind, "a read that failed is no proof")
			assert.Contains(t, proof.Note, tc.note)
			assert.Contains(t, proof.Note, "may still run")
			assert.Zero(t, queue.lostCalls, "the queue is not asked while the state of the cluster is unknown")
		})
	}
}

func TestStatus_NamesTheClusterInTheSkyCallSoAClusterOfAnotherUserIsListed(t *testing.T) {
	t.Parallel()

	h, _, sky, _ := newHost(t, hostConfig(placement()))
	sky.Plan(`[]`, "status")

	status, err := h.Status(t.Context())

	require.NoError(t, err)
	assert.Equal(t, model.HostAbsent, status.State)
	assert.True(t, sky.Called("status", "-r", "-o", "json", clusterName), "an unnamed call lists only the clusters of the current user")
}
