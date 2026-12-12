package ssh_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

const controlDir = "/state/ssh-control"

// folderAt gives the host a folder maker that returns dir.
func folderAt(dir string) ssh.Option {
	return ssh.WithControlFolder(func() (string, error) { return dir, nil })
}

// countingFolder gives the host a folder maker that counts its calls and fails with err when err is set.
func countingFolder(calls *int, err error) ssh.Option {
	return ssh.WithControlFolder(func() (string, error) {
		*calls++

		return controlDir, err
	})
}

// sharedOptions are the ssh options that a host with the folder and the default idle time sends on every call.
func sharedOptions() []string {
	return []string{"ControlMaster=auto", "ControlPersist=60", `ControlPath="/state/ssh-control/%C"`}
}

// controlWords returns the options of a call that set a control key.
func controlWords(options []string) []string {
	return slices.DeleteFunc(slices.Clone(options), func(o string) bool { return !strings.HasPrefix(o, "Control") })
}

func upWith(t *testing.T, cfg model.HostConfig, opts ...ssh.Option) *sshtest.Machine {
	t.Helper()

	m := sshtest.New(hosttest.Working)
	runner := &hosttest.SSHConfig{Answer: hosttest.CleanSSHConfig, Next: m.SSH()}

	h, err := ssh.New("gates", cfg, runner, opts...)
	require.NoError(t, err)
	require.NoError(t, h.Up(t.Context()))
	require.NotEmpty(t, m.Options)

	return m
}

func TestNew_AHostWithAControlFolderSharesOneConnectionOnEveryCall(t *testing.T) {
	t.Parallel()

	m := upWith(t, config(), folderAt(controlDir))

	for _, options := range m.Options {
		assert.Equal(t, sharedOptions(), controlWords(options))
	}
}

func TestNew_ControlPersistZeroOrNoFolderOpensOneConnectionForEachCall(t *testing.T) {
	t.Parallel()

	off := configWith(model.TextEntry(ssh.BlockUser, "lane"), model.TextEntry(ssh.BlockWorkRoot, sshtest.Root+"/work"), model.TextEntry(ssh.BlockControlPersist, "0"))

	for name, m := range map[string]*sshtest.Machine{
		"persist zero": upWith(t, off, folderAt(controlDir)),
		"no folder":    upWith(t, config()),
	} {
		for _, options := range m.Options {
			assert.Empty(t, controlWords(options), name)
		}
	}
}

func TestNew_AHostDeclaredCredentialsNoneKeepsOneControlMasterNoAndOneControlPathNone(t *testing.T) {
	t.Parallel()

	m := upWith(t, declaredNone(), folderAt(controlDir))

	for _, options := range m.Options {
		assert.Equal(t, []string{"ControlMaster=no", "ControlPath=none"}, controlWords(options))
	}
}

func TestNew_AControlFolderThatMakesTheSocketPathTooLongIsRefusedAtLoad(t *testing.T) {
	t.Parallel()

	_, err := ssh.New("gates", config(), sshtest.New(hosttest.Working).SSH(), folderAt("/state/"+strings.Repeat("x", 60)))

	require.ErrorIs(t, err, link.ErrConfig)
	assert.Contains(t, err.Error(), "host.ssh.control_persist")
}

func TestNew_ASharingHostMakesTheFolderOnceAndNamesTheKeyWhenTheFolderIsRefused(t *testing.T) {
	t.Parallel()

	calls := 0

	_, err := ssh.New("gates", config(), sshtest.New(hosttest.Working).SSH(), countingFolder(&calls, errors.New("/state/ssh-control is not a folder")))

	require.ErrorIs(t, err, link.ErrConfig)
	assert.Equal(t, 1, calls)
	assert.Contains(t, err.Error(), "is not a folder")
	assert.Contains(t, err.Error(), "`host.ssh.control_persist` to `0`")
}

func TestNew_AHostThatSharesNothingNeverMakesTheFolderAndLoadsOverARefusingFolder(t *testing.T) {
	t.Parallel()

	off := configWith(model.TextEntry(ssh.BlockUser, "lane"), model.TextEntry(ssh.BlockWorkRoot, sshtest.Root+"/work"), model.TextEntry(ssh.BlockControlPersist, "0"))

	for name, cfg := range map[string]model.HostConfig{"persist zero": off, "credentials none": declaredNone()} {
		calls := 0

		_, err := ssh.New("gates", cfg, sshtest.New(hosttest.Working).SSH(), countingFolder(&calls, errors.New("refused")))

		require.NoError(t, err, name)
		assert.Zero(t, calls, name)
	}
}
