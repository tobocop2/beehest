package skypilot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

const upList = `[{"name": "lane-host", "status": "UP"}, {"name": "other", "status": "UP"}]`

func TestHost_ALostJobOnAClusterThatSkyNoLongerListsIsProvedGone(t *testing.T) {
	t.Parallel()

	h, queue, sky, ssh := newHost(t, hostConfig(placement()))
	sky.Plan(`[{"name": "other", "status": "UP"}]`, "status")

	proof, err := h.LostProof(t.Context(), "1")

	require.NoError(t, err)
	assert.Equal(t, model.LostGone, proof.Kind, "a cluster that SkyPilot does not list runs no job")
	assert.Contains(t, proof.Note, clusterName)
	assert.True(t, sky.Called("status", "-r"), "the read refreshes the state of the cloud")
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

func TestHost_ALostJobHasNoProofWhenSkyCannotBeReadOrTheClusterIsNotUp(t *testing.T) {
	t.Parallel()

	for name, plan := range map[string]func(sky *proctest.Scripted){
		"sky cannot be reached":    func(sky *proctest.Scripted) { sky.PlanFail("sky: no api server", "status") },
		"sky answers an odd text":  func(sky *proctest.Scripted) { sky.Plan("not a list", "status") },
		"the cluster is starting":  func(sky *proctest.Scripted) { sky.Plan(`[{"name": "lane-host", "status": "INIT"}]`, "status") },
		"the cluster is stopped":   func(sky *proctest.Scripted) { sky.Plan(`[{"name": "lane-host", "status": "STOPPED"}]`, "status") },
		"sky lists nothing at all": func(sky *proctest.Scripted) { sky.Plan("null", "status") },
		"sky has no answer":        func(*proctest.Scripted) {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, queue, sky, _ := newHost(t, hostConfig(placement()))
			queue.lost = model.LostProof{Kind: model.LostEnded, Note: "the queue would prove it"}

			plan(sky)

			proof, err := h.LostProof(t.Context(), "1")

			require.NoError(t, err, "no proof is not an error")
			assert.Empty(t, proof.Kind, "a read that failed is no proof")
			assert.Contains(t, proof.Note, "cannot be read")
			assert.Contains(t, proof.Note, "may still run")
			assert.Zero(t, queue.lostCalls, "the queue is not asked while the state of the cluster is unknown")
		})
	}
}
