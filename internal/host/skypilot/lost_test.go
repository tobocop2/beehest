package skypilot

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestWait_ACommitThatGoesAwayDuringTheBankIsInTheLog(t *testing.T) {
	t.Parallel()

	log := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(log, nil))
	sky, ssh := (&proctest.Scripted{}).Strict(refuseCancelWithoutYes), &proctest.Scripted{}
	sky.Plan(upList, "status")
	sky.Plan(queuedJob(7, "gate-n1", "SUCCEEDED"), "queue")
	ssh.PlanResult(model.CommandResult{ExitCode: 1}, "sh", ".beehest/draining")
	ssh.Plan("/home/lane\n", "pwd")
	clock := &stepClock{now: time.Unix(1_000_000, 0)}
	h, err := New(clusterName, hostConfig(nil), sky, hosttest.Vanishing(ssh, "/home/lane/job"), WithClock(clock.clock()), WithLogger(logger))
	require.NoError(t, err)

	_, err = h.Wait(t.Context(), lostJobID)

	require.NoError(t, err)
	assert.Contains(t, log.String(), "repository=/home/lane/job/tree commit="+hosttest.VanishedCommit)
}
