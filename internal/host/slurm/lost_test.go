package slurm

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestWait_ACommitThatGoesAwayDuringTheBankIsInTheLog(t *testing.T) {
	t.Parallel()

	log := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(log, nil))
	head := &proctest.Scripted{}
	head.Plan("/home/lane\n", "pwd")
	head.Plan("COMPLETED\n", "squeue")
	clock := jobwait.Clock{Poll: 1, Now: time.Now, Sleep: proc.Sleep}
	h := New(link.New("lane-host", hosttest.Vanishing(head, gateFolder)), queueConfig(), stubSlot{}, WithClock(clock), WithLogger(logger))

	_, err := h.Wait(deadline(t), "5-n")

	require.NoError(t, err)
	assert.Contains(t, log.String(), "repository="+gateFolder+"/tree commit="+hosttest.VanishedCommit)
}
