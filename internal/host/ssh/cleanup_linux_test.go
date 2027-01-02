package ssh_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// cleaned is one result of a cleanup.
type cleaned struct {
	run model.Cleanup
	err error
}

// cleanInBackground runs the cleanup of h and sends its result.
func cleanInBackground(t *testing.T, h *ssh.Host) <-chan cleaned {
	t.Helper()

	done := make(chan cleaned, 1)

	go func() {
		run, err := h.Cleanup(t.Context())
		done <- cleaned{run, err}
	}()

	return done
}

// holdingCommand is a command that writes the file cleaning in root and then waits for the file cleaned.
func holdingCommand(root string) string {
	return "touch " + filepath.Join(root, "cleaning") + "; " + exectest.LoopUntil("test -e "+filepath.Join(root, "cleaned"))
}

// recordingRunner keeps everything that the host printed.
type recordingRunner struct {
	inner proc.Runner

	mu      *sync.Mutex
	printed *strings.Builder
}

func (r recordingRunner) Run(ctx context.Context, args []string) model.CommandResult {
	result := r.inner.Run(ctx, args)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.printed.WriteString(result.Stdout + result.Stderr)

	return result
}

func TestCleanup_ItWaitsForARunningJobAndHoldsBackANewOne(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	h := tools.host(t, holdingCommand(tools.root))
	cleaning := func() bool { return exists(filepath.Join(tools.root, "cleaning")) }

	first := newEngine(t, tools.root, "a").submit(model.DefaultClass, 1)
	eventually(t, "the first job starts", first.started)

	refused := cleanInBackground(t, h)
	eventually(t, "the cleanup beside a job ends with no run", func() bool { return len(refused) == 1 })
	assert.Equal(t, cleaned{run: model.Cleanup{State: model.CleanupBusy}}, <-refused)
	assert.False(t, cleaning(), "no command runs beside a job")

	first.release()
	require.NoError(t, first.wait())

	done := cleanInBackground(t, h)
	eventually(t, "the command starts after the job", cleaning)

	load, err := h.ReadLoad(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.WholeHostUse{Held: true, Unit: "beehest-cleanup"}, load.Whole)
	assert.Equal(t, model.CleanupRunning, load.Cleanup.State)
	assert.False(t, load.Cleanup.Started.IsZero())

	second := newEngine(t, tools.root, "b").submit(model.DefaultClass, 1)
	still(t, "a job started while the command runs", second.started)

	require.NoError(t, os.WriteFile(filepath.Join(tools.root, "cleaned"), nil, 0o600))

	end := <-done
	require.NoError(t, end.err)
	assert.Equal(t, model.CleanupEnded, end.run.State)
	assert.Zero(t, end.run.Exit)
	eventually(t, "the second job starts after the command", second.started)
}

func TestCleanup_TwoEnginesRunOneCommand(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	command := "echo ran >> " + filepath.Join(tools.root, "ran") + "; " + holdingCommand(tools.root)

	one, two := cleanInBackground(t, tools.host(t, command)), cleanInBackground(t, tools.host(t, command))
	eventually(t, "the command starts", func() bool { return exists(filepath.Join(tools.root, "cleaning")) })
	still(t, "an engine did not wait for the command", func() bool { return len(one)+len(two) > 0 })
	require.NoError(t, os.WriteFile(filepath.Join(tools.root, "cleaned"), nil, 0o600))

	for _, done := range []<-chan cleaned{one, two} {
		end := <-done
		require.NoError(t, end.err)
		assert.Equal(t, model.CleanupEnded, end.run.State, "both engines get the result of the one command")
	}

	text, err := os.ReadFile(filepath.Join(tools.root, "ran"))
	require.NoError(t, err)
	assert.Equal(t, "ran\n", string(text))
	assert.Equal(t, 1, tools.starts(t), "the second engine started no unit")
}

func TestCleanup_ItsOutputStaysOnTheHost(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	const token = "token-5f1c"

	tools := newCleanupTools(t)
	printed := &strings.Builder{}
	runner := recordingRunner{inner: tools.runner(), mu: &sync.Mutex{}, printed: printed}
	h := cleanupHost(t, tools.root, "head -c 1048576 /dev/zero | tr '\\0' x; echo "+token+" >&2; exit 3", runner)

	got, err := h.Cleanup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.CleanupEnded, got.State)
	assert.Equal(t, 3, got.Exit)

	_, err = h.ReadLoad(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, printed.String(), token)

	log, err := os.ReadFile(filepath.Join(tools.root, ".beehest", "cleanup.log"))
	require.NoError(t, err)
	assert.Len(t, log, 65536)
	assert.True(t, strings.HasSuffix(string(log), token+"\n"), "the log keeps the end of the output, with the error stream")
}

func TestCleanup_ACommandThatSystemdStopsLeavesItsLogAndNoEnd(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	done := cleanInBackground(t, tools.host(t, "echo before the stop; "+holdingCommand(tools.root)))
	eventually(t, "the command starts", func() bool { return exists(filepath.Join(tools.root, "cleaning")) })

	text, err := os.ReadFile(filepath.Join(tools.folder, "leader"))
	require.NoError(t, err)
	leader, err := strconv.Atoi(strings.TrimSpace(string(text)))
	require.NoError(t, err)
	require.Greater(t, leader, 1)
	require.NoError(t, syscall.Kill(-leader, syscall.SIGTERM), "the stop of a unit signals each of its processes")

	end := <-done
	require.NoError(t, end.err)
	assert.Equal(t, model.CleanupStopped, end.run.State)

	eventually(t, "the log keeps the output", func() bool {
		log, err := os.ReadFile(filepath.Join(tools.root, ".beehest", "cleanup.log"))

		return err == nil && string(log) == "before the stop\n"
	})
}

func TestCleanup_TheCommandGetsNoLockFileAndItsTextUnchanged(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	tools := newCleanupTools(t)
	h := tools.host(t, `test -e /proc/self/fd/7 && exit 7; test -e /proc/self/fd/3 && exit 4; echo 'it''s "quoted"' $((1 + 1)) %s`)

	got, err := h.Cleanup(t.Context())
	require.NoError(t, err)
	assert.Zero(t, got.Exit, "a process that the command leaves behind must not keep the host closed")

	log, err := os.ReadFile(filepath.Join(tools.root, ".beehest", "cleanup.log"))
	require.NoError(t, err)
	assert.Equal(t, "its \"quoted\" 2 %s\n", string(log), "the shell of the command reads the text as the project wrote it")
}
