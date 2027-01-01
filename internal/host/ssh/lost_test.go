package ssh_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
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

// commandLines keeps each command line that reaches the runner inside.
type commandLines struct {
	proc.Runner
	of *[]string
}

func (c commandLines) Run(ctx context.Context, args []string) model.CommandResult {
	*c.of = append(*c.of, strings.Join(args, " "))

	return c.Runner.Run(ctx, args)
}

func TestWait_AHostWithNoLogAsksForNoCommitThatGoesAway(t *testing.T) {
	t.Parallel()

	var lines []string

	machine := commandLines{Runner: hosttest.Vanishing(sshtest.New(hosttest.Working).SSH(), gateFolder), of: &lines}
	h, err := ssh.New("gates", config(), machine, ssh.WithClock(newClock().clock()))
	require.NoError(t, err)

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: hosttest.FailingCommand})
	require.NoError(t, err)

	_, err = h.Wait(t.Context(), id)

	require.NoError(t, err)
	assert.Contains(t, strings.Join(lines, "\n"), "for-each-ref", "control: the bank looked")
	assert.NotContains(t, strings.Join(lines, "\n"), "cat-file")
}
