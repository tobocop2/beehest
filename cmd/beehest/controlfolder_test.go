package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/slurm"
	"github.com/tobocop2/beehest/internal/host/slurmtest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// shortState returns a state folder whose path is short, because a socket path has a length limit that t.TempDir can pass.
// It returns the folder and the function that gives it.
func shortState(t *testing.T) (string, func() (string, error)) {
	t.Helper()

	dir, err := os.MkdirTemp("/tmp", "c")
	require.NoError(t, err)

	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })

	return dir, func() (string, error) { return dir, nil }
}

func TestControlFolder_MakesTheFolderInTheStateFolder(t *testing.T) {
	t.Parallel()

	root, state := shortState(t)

	dir, err := controlFolder(state)

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "ssh-control"), dir)
	assert.DirExists(t, dir)
}

func TestControlFolder_ATableWithNoStateFolderShareNothing(t *testing.T) {
	t.Parallel()

	dir, err := controlFolder(nil)

	require.NoError(t, err)
	assert.Empty(t, dir)
}

func TestControlFolder_RefusesWhenTheStateFolderIsUnknownOrTheFolderIsRefused(t *testing.T) {
	t.Parallel()

	errState := errors.New("no home folder")

	_, err := controlFolder(func() (string, error) { return "", errState })
	require.ErrorIs(t, err, errState)

	file := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	_, err = controlFolder(func() (string, error) { return file, nil })
	require.ErrorContains(t, err, "cannot make the folder")
}

func TestSSHHostOn_TheCallsOfTheHostShareOneConnectionThroughTheFolderOfTheState(t *testing.T) {
	t.Parallel()

	root, state := shortState(t)
	machine := sshtest.New(hosttest.Working)

	built, err := sshHostOn(sshProject(), state, machine.SSH(), slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	require.NoError(t, built.Up(t.Context()))
	require.NotEmpty(t, machine.Options)

	for _, options := range machine.Options {
		assert.Contains(t, options, "ControlMaster=auto")
		assert.Contains(t, options, `ControlPath="`+filepath.Join(root, "ssh-control")+`/%C"`)
	}
}

func TestSSHHostOn_AStateFolderThatCannotHoldTheFolderStopsTheBuild(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	_, err := sshHostOn(sshProject(), func() (string, error) { return file, nil }, sshtest.New(hosttest.Working).SSH(), slog.New(slog.DiscardHandler))

	require.ErrorIs(t, err, link.ErrConfig)
}

func slurmProject() model.Project {
	return model.Project{Name: "p", BuildHost: slurmtest.Target, Host: &model.HostConfig{Provider: slurm.Name, MaxRun: time.Hour, Block: model.NewBlock("test", nil)}}
}

func TestNewSlurmHost_TheCallsOfTheHostShareOneConnectionThroughTheFolderOfTheState(t *testing.T) {
	t.Parallel()

	root, state := shortState(t)
	cluster := slurmtest.New(hosttest.Working)
	cluster.Up = true
	spy := &callSpy{inner: cluster.SSH()}

	built, err := newSlurmHost(slurmProject(), state, spy)
	require.NoError(t, err)
	assert.DirExists(t, filepath.Join(root, "ssh-control"))
	require.NoError(t, built.Up(t.Context()))
	require.NotEmpty(t, spy.calls)

	for _, call := range spy.calls {
		assert.Contains(t, call, "ControlMaster=auto")
		assert.Contains(t, call, `ControlPath="`+filepath.Join(root, "ssh-control")+`/%C"`)
	}
}

func TestNewSlurmHost_AStateFolderThatCannotHoldTheFolderStopsTheBuild(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	_, err := newSlurmHost(slurmProject(), func() (string, error) { return file, nil }, slurmtest.New(hosttest.Working).SSH())

	require.ErrorIs(t, err, link.ErrConfig)
}

// callSpy keeps the command line of each call that it passes on.
type callSpy struct {
	inner proc.Runner

	mu    sync.Mutex
	calls []string
}

func (s *callSpy) Run(ctx context.Context, args []string) model.CommandResult {
	s.mu.Lock()
	s.calls = append(s.calls, strings.Join(args, " "))
	s.mu.Unlock()

	return s.inner.Run(ctx, args)
}

// hostsOver returns a table whose ssh hosts reach a working machine through the state folder that state gives.
func hostsOver(state func() (string, error)) adapters {
	table := newAdapters(nil, nil, nil)
	machine := sshtest.New(hosttest.Working)
	table.hosts = hostEntries(nil, state, &runLog{out: io.Discard}, &hosttest.SSHConfig{Answer: hosttest.CleanSSHConfig, Next: machine.SSH()})

	return table
}

// sshProjectWith returns the ssh project with the credentials value and the entries added to its block.
func sshProjectWith(credentials model.HostCredentials, entries ...model.BlockEntry) model.Project {
	project := sshProject()
	project.Host.Credentials = credentials
	base := []model.BlockEntry{model.TextEntry(ssh.BlockUser, "lane"), model.TextEntry(ssh.BlockWorkRoot, sshtest.Root+"/work"), model.TextEntry(ssh.BlockKnownHosts, model.KnownHostsStrict)}
	project.Host.Block = model.NewBlock("test", append(base, entries...))

	return project
}

func TestSSHHostOn_AHostThatSharesNothingNeedsNoFolderAndACheckMakesNone(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	root, state := shortState(t)

	for name, project := range map[string]model.Project{
		"persist zero":     sshProjectWith("", model.TextEntry(ssh.BlockControlPersist, "0")),
		"credentials none": sshProjectWith(model.HostCredentialsNone),
	} {
		require.NoError(t, hostsOver(func() (string, error) { return file, nil }).checkHosts(t.Context(), project), name+" over a state that is a file")

		require.NoError(t, hostsOver(state).checkHosts(t.Context(), project), name)
		assert.NoDirExists(t, filepath.Join(root, "ssh-control"), name+": check makes no folder")
	}
}

func TestSSHHostOn_AHostThatSharesAConnectionMakesTheFolderAndNamesTheKeyWhenItIsRefused(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	err := hostsOver(func() (string, error) { return file, nil }).checkHosts(t.Context(), sshProjectWith(""))

	require.ErrorIs(t, err, link.ErrConfig)
	assert.Contains(t, err.Error(), "`host.ssh.control_persist` to `0`")

	root, state := shortState(t)

	require.NoError(t, hostsOver(state).checkHosts(t.Context(), sshProjectWith("", model.TextEntry(ssh.BlockControlPersist, "30s"))))
	assert.DirExists(t, filepath.Join(root, "ssh-control"))
}

func TestNewSlurmHost_AHeadNodeThatSharesNothingNeedsNoFolder(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	off := slurmProject()
	off.Host.Block = model.NewBlock("test", []model.BlockEntry{model.TextEntry(slurm.BlockControlPersist, "0")})

	none := slurmProject()
	none.Host.Credentials = model.HostCredentialsNone

	for name, project := range map[string]model.Project{"persist zero": off, "credentials none": none} {
		_, err := newSlurmHost(project, func() (string, error) { return file, nil }, slurmtest.New(hosttest.Working).SSH())

		require.NoError(t, err, name)
	}
}
