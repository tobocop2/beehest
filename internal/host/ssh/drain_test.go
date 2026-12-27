package ssh_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

// drainFile is the drain marker of the work root of an engine.
func (e *engine) drainFile() string { return filepath.Join(e.root, ".beehest", "drain") }

// waitingFile is the marker of a job that waits.
func (j *job) waitingFile() string {
	return filepath.Join(j.e.root, ".beehest", j.unit+".waiting")
}

func TestHostDrain_ARunningJobFinishesAndAWaitingJobDoesNotStart(t *testing.T) {
	t.Parallel()

	requireFlock(t)

	root := t.TempDir()
	a, b := newEngine(t, root, "a"), newEngine(t, root, "b")

	ja := a.submit("mutation", 1)
	eventually(t, "the first job starts", ja.started)

	jb := b.submit("mutation", 1)
	eventually(t, "the second job waits", func() bool { return exists(jb.waitingFile()) })

	require.NoError(t, os.WriteFile(a.drainFile(), nil, 0o600))
	ja.release()
	require.NoError(t, ja.wait(), "the drain does not stop the running job")

	still(t, "the waiting job started on a drained host", jb.started)
	still(t, "the waiting job started on a drained host at a later try", jb.started)
	assert.FileExists(t, jb.waitingFile())

	require.NoError(t, os.Remove(a.drainFile()))
	eventually(t, "the waiting job starts after the drain ended", jb.started)
}

func TestSubmit_AReplayOnADrainedHostFindsTheJobThatItStarted(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	h, _, _ := newHost(t, m, config())
	spec := model.JobSpec{Name: "gate", Command: "true", Key: "run-1/gate"}

	first, err := h.Submit(t.Context(), spec)
	require.NoError(t, err)

	m.Mu.Lock()
	m.Files[sshtest.Root+"/work/.beehest/drain"] = true
	m.Mu.Unlock()

	again, err := h.Submit(t.Context(), spec)
	require.NoError(t, err, "the job runs already, so the replay takes no new place on the host")
	assert.Equal(t, first, again)

	spec.Key = "run-2/gate"
	_, err = h.Submit(t.Context(), spec)
	require.ErrorIs(t, err, ssh.ErrDraining)
	assert.Len(t, m.Units, 1, "a refused job starts no unit")
}
