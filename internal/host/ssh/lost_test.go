package ssh_test

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

func TestWait_ACommitThatGoesAwayDuringTheBankIsInTheLog(t *testing.T) {
	t.Parallel()

	log := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(log, nil))
	machine := hosttest.Vanishing(sshtest.New(hosttest.Working).SSH(), gateFolder)
	h, err := ssh.New("gates", config(), machine, ssh.WithClock(newClock().clock()), ssh.WithLogger(logger))
	require.NoError(t, err)

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: hosttest.FailingCommand})
	require.NoError(t, err)

	_, err = h.Wait(t.Context(), id)

	require.NoError(t, err)
	assert.Contains(t, log.String(), "repository="+gateFolder+"/tree commit="+hosttest.VanishedCommit)
}
