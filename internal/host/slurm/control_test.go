package slurm

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/slurmtest"
	"github.com/tobocop2/beehest/internal/model"
)

// folderAt gives the host a folder maker that returns dir.
func folderAt(dir string) Option {
	return WithControlFolder(func() (string, error) { return dir, nil })
}

// countingFolder gives the host a folder maker that counts its calls and returns err.
func countingFolder(calls *int, err error) Option {
	return WithControlFolder(func() (string, error) {
		*calls++

		return "/state/ssh-control", err
	})
}

const controlLine = `-o ControlMaster=auto -o ControlPersist=60 -o ControlPath="/state/ssh-control/%C" --`

func upCalls(t *testing.T, cfg model.HostConfig, opts ...Option) []string {
	t.Helper()

	f := slurmtest.New(hosttest.Working)
	f.Up = true
	s := &spy{inner: &hosttest.SSHConfig{Answer: hosttest.CleanSSHConfig, Next: f.SSH()}}

	h, err := NewHost(slurmtest.Target, cfg, s, append([]Option{fastClock()}, opts...)...)
	require.NoError(t, err)
	require.NoError(t, h.Up(t.Context()))
	require.NotEmpty(t, s.calls)

	return s.calls
}

func TestNewHost_AHeadNodeWithAControlFolderSharesOneConnectionOnEveryCall(t *testing.T) {
	t.Parallel()

	for _, call := range upCalls(t, hostConfig(), folderAt("/state/ssh-control")) {
		assert.Contains(t, call, controlLine)
	}
}

func TestNewHost_ControlPersistZeroOrNoFolderOpensOneConnectionForEachCall(t *testing.T) {
	t.Parallel()

	off := hostConfigWith(model.TextEntry(BlockUser, "lane"), model.TextEntry(BlockControlPersist, "0"))

	for name, calls := range map[string][]string{
		"persist zero": upCalls(t, off, folderAt("/state/ssh-control")),
		"no folder":    upCalls(t, hostConfig()),
	} {
		for _, call := range calls {
			assert.NotContains(t, call, "Control", name)
		}
	}
}

func TestNewHost_AHeadNodeDeclaredCredentialsNoneGetsNoControlOption(t *testing.T) {
	t.Parallel()

	cfg := hostConfig()
	cfg.Credentials = model.HostCredentialsNone

	for _, call := range upCalls(t, cfg, folderAt("/state/ssh-control"))[1:] {
		assert.NotContains(t, call, "ControlMaster=auto", call)
		assert.NotContains(t, call, "ControlPersist", call)
		assert.Equal(t, 1, strings.Count(call, "ControlMaster"), call)
	}
}

func TestNewHost_AControlFolderThatMakesTheSocketPathTooLongIsRefusedAtLoad(t *testing.T) {
	t.Parallel()

	_, err := NewHost(slurmtest.Target, hostConfig(), slurmtest.New(hosttest.Working).SSH(), folderAt("/state/"+strings.Repeat("x", 60)))

	require.ErrorIs(t, err, link.ErrConfig)
	assert.Contains(t, err.Error(), "host.slurm.control_persist")
}

func TestNewHost_ASharingHeadNodeMakesTheFolderOnceAndNamesTheKeyWhenTheFolderIsRefused(t *testing.T) {
	t.Parallel()

	calls := 0

	_, err := NewHost(slurmtest.Target, hostConfig(), slurmtest.New(hosttest.Working).SSH(), countingFolder(&calls, errors.New("/state/ssh-control has mode 0755")))

	require.ErrorIs(t, err, link.ErrConfig)
	assert.Equal(t, 1, calls)
	assert.Contains(t, err.Error(), "has mode 0755")
	assert.Contains(t, err.Error(), "`host.slurm.control_persist` to `0`")
}

func TestNewHost_AHeadNodeThatSharesNothingNeverMakesTheFolderAndLoadsOverARefusingFolder(t *testing.T) {
	t.Parallel()

	off := hostConfigWith(model.TextEntry(BlockUser, "lane"), model.TextEntry(BlockControlPersist, "0"))
	none := hostConfig()
	none.Credentials = model.HostCredentialsNone

	for name, cfg := range map[string]model.HostConfig{"persist zero": off, "credentials none": none} {
		calls := 0

		_, err := NewHost(slurmtest.Target, cfg, slurmtest.New(hosttest.Working).SSH(), countingFolder(&calls, errors.New("refused")))

		require.NoError(t, err, name)
		assert.Zero(t, calls, name)
	}
}
