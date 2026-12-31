//go:build live

package ssh_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
)

// localSSH runs the remote words on this machine, through sh as the login shell of a host would. The scheduler does not know the link, so the
// command lines of systemd-run and systemctl are the real ones.
// The runtime folder is that of the user, or the one named here.
type localSSH struct{ runtime string }

func (l localSSH) Run(ctx context.Context, args []string) model.CommandResult {
	// The first "--" ends the options of ssh. A later one belongs to the remote command.
	at := slices.Index(args, "--")

	var stdout, stderr strings.Builder

	cmd := exec.CommandContext(ctx, "sh", "-c", strings.Join(args[at+2:], " ")) //nolint:gosec // the words are quoted by the link
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	if l.runtime != "" {
		cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+l.runtime)
	}

	err := cmd.Run()
	if err == nil {
		return model.CommandResult{Stdout: stdout.String(), Stderr: stderr.String()}
	}

	var exit *exec.ExitError
	if !asExit(err, &exit) {
		return model.CommandResult{ExitCode: 255, Stderr: err.Error()}
	}

	return model.CommandResult{ExitCode: exit.ExitCode(), Stdout: stdout.String(), Stderr: stderr.String()}
}

func asExit(err error, target **exec.ExitError) bool {
	e, ok := err.(*exec.ExitError) //nolint:errorlint // exec returns the value itself

	if ok {
		*target = e
	}

	return ok
}

// TestLive_AJobRunsAsASystemdUserUnit runs the adapter against the systemd of this machine. It needs linger for the login user (Up refuses otherwise)
// and the variable BEEHEST_LIVE_SYSTEMD. Every unit is named beehest-livetest* and every file lives in a folder named beehest-live-*.
func TestLive_AJobRunsAsASystemdUserUnit(t *testing.T) {
	if os.Getenv("BEEHEST_LIVE_SYSTEMD") == "" {
		t.Skip("set BEEHEST_LIVE_SYSTEMD=1 to run against the systemd of this machine")
	}

	root, err := os.MkdirTemp("", "beehest-live-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })

	n := 0
	cfg := model.HostConfig{Provider: ssh.Name, MaxRun: 2 * time.Minute, StaleMinutes: 5, Block: model.NewBlock("test", []model.BlockEntry{model.TextEntry(ssh.BlockWorkRoot, root)})}

	h, err := ssh.New("localhost", cfg, localSSH{}, ssh.WithBank(func(context.Context) error { return nil }),
		ssh.WithNonce(func() string { n++; return "livetest" + strconv.Itoa(n) }))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()

	require.NoError(t, h.Up(ctx))

	wait := func(command string) model.JobState {
		id, err := h.Submit(ctx, model.JobSpec{Name: "live", Command: command})
		require.NoError(t, err)

		state, err := h.Wait(ctx, id)
		require.NoError(t, err)

		return state
	}

	assert.Equal(t, model.JobSucceeded, wait(`echo "pid $$ home ${HOME}" > "`+filepath.Join(root, "out")+`"; exit 0`))
	assert.Equal(t, model.JobFailed, wait("exit 3"))

	text, err := os.ReadFile(filepath.Join(root, "out"))
	require.NoError(t, err)
	assert.Regexp(t, `^pid [0-9]+ home /`, string(text), "the dollar signs reach the shell of the job")

	id, err := h.Submit(ctx, model.JobSpec{Name: "live", Command: "setsid sleep 113 & sleep 114"})
	require.NoError(t, err)
	require.NoError(t, h.Cancel(ctx, id))

	state, err := h.Wait(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, model.JobCanceled, state)
	assert.Error(t, exec.CommandContext(ctx, "pgrep", "-f", "sleep 113").Run(), "the setsid child died with the unit")
}

// TestLive_TheCleanupRunsOnceAsAUnitOfTheUser runs the cleanup against the systemd of this machine, with two hosts at once. The command frees nothing and writes only in the folder of the test.
func TestLive_TheCleanupRunsOnceAsAUnitOfTheUser(t *testing.T) {
	if os.Getenv("BEEHEST_LIVE_SYSTEMD") == "" {
		t.Skip("set BEEHEST_LIVE_SYSTEMD=1 to run against the systemd of this machine")
	}

	root, err := os.MkdirTemp("", "beehest-live-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
	require.NoError(t, os.Mkdir(filepath.Join(root, ".beehest"), 0o700))

	// The folder leads to the systemd of the user, and the record of the test stays in it.
	runtime := filepath.Join(root, "runtime")
	require.NoError(t, os.Mkdir(runtime, 0o700))

	for _, name := range []string{"bus", "systemd"} {
		require.NoError(t, os.Symlink(filepath.Join("/run/user", strconv.Itoa(os.Getuid()), name), filepath.Join(runtime, name)))
	}

	command := `echo "home ${HOME} in $(pwd) limit $(systemctl --user show -p RuntimeMaxUSec --value beehest-cleanup)" >> ran; sleep 2; exit 3`
	ends := make(chan model.Cleanup, 2)

	for range 2 {
		h := cleanupHost(t, root, command, localSSH{runtime: runtime})

		go func() {
			run, err := h.Cleanup(t.Context())
			assert.NoError(t, err)
			ends <- run
		}()
	}

	for range 2 {
		end := <-ends
		assert.Equal(t, model.CleanupEnded, end.State)
		assert.Equal(t, 3, end.Exit)
	}

	text, err := os.ReadFile(filepath.Join(root, "ran"))
	require.NoError(t, err)
	assert.Regexp(t, `^home /\S+ in `+root+` limit 10min\n$`, string(text), "one run, in the work root, with the limit")
}
