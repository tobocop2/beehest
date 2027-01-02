package ssh_test

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
)

// whole is the slot of a job of the class that takes the whole host.
func whole(class string) model.Slot { return model.Slot{Class: class, Count: 1, Whole: true} }

// waits reports whether the job waits on the host.
func (j *job) waits() bool { return exists(j.waitingFile()) }

// readRoot reads the load of the work root with the real read script.
func readRoot(t *testing.T, root string) model.HostLoad {
	t.Helper()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	h, err := ssh.New("gates", configRoot(root), localRunner{})
	require.NoError(t, err)

	load, err := h.ReadLoad(t.Context())
	require.NoError(t, err)

	return load
}

func TestWholeHost_TheJobWaitsForEachRunningJobAndGoesBeforeALaterOne(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b, c := newEngine(t, root, "a"), newEngine(t, root, "b"), newEngine(t, root, "c")

	first := a.submit("gate", 2)
	eventually(t, "the first job starts", first.started)

	alone := b.submitSlot(whole("bench"))
	eventually(t, "the whole-host job waits", alone.waits)

	later := c.submit("gate", 2)
	eventually(t, "a later job waits although a slot is free", later.waits)

	still(t, "the whole-host job started beside a running job", alone.started)
	still(t, "a later job passed the whole-host job", later.started)

	first.release()
	eventually(t, "the whole-host job starts when the host is empty", alone.started)
	still(t, "a job started beside the whole-host job", later.started)

	alone.release()
	eventually(t, "the later job starts after the whole-host job", later.started)
}

func TestWholeHost_AJobWithNoSlotWaitsToo(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b := newEngine(t, root, "a"), newEngine(t, root, "b")

	alone := a.submitSlot(whole("bench"))
	eventually(t, "the whole-host job starts", alone.started)

	plain := b.submit("", 0)
	eventually(t, "the job with no slot waits", plain.waits)
	still(t, "a job with no slot started beside the whole-host job", plain.started)

	alone.release()
	eventually(t, "the job with no slot starts after the whole-host job", plain.started)
}

func TestWholeHost_AJobWithNoSlotHoldsTheWholeHostJobBack(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b := newEngine(t, root, "a"), newEngine(t, root, "b")

	plain := a.submit("", 0)
	eventually(t, "the job with no slot starts", plain.started)

	alone := b.submitSlot(whole("bench"))
	eventually(t, "the whole-host job waits", alone.waits)
	still(t, "the whole-host job started beside a job with no slot", alone.started)

	plain.release()
	eventually(t, "the whole-host job starts", alone.started)
}

func TestWholeHost_AJobThatWaitsForASlotGivesItsShareOfTheHostBack(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b, c := newEngine(t, root, "a"), newEngine(t, root, "b"), newEngine(t, root, "c")

	first := a.submit("gate", 1)
	eventually(t, "the first job starts", first.started)

	next := b.submit("gate", 1)
	eventually(t, "the next job waits for the slot", next.waits)

	alone := c.submitSlot(whole("bench"))
	eventually(t, "the whole-host job waits", alone.waits)
	still(t, "the whole-host job started beside a running job", alone.started)

	first.release()
	eventually(t, "the whole-host job starts although a job waits for a slot", alone.started)
	still(t, "a job started beside the whole-host job", next.started)

	alone.release()
	eventually(t, "the next job starts after the whole-host job", next.started)
}

func TestWholeHost_TwoWholeJobsNeverOverlap(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b := newEngine(t, root, "a"), newEngine(t, root, "b")

	first := a.submitSlot(whole("bench"))
	eventually(t, "the first whole-host job starts", first.started)

	second := b.submitSlot(whole("load"))
	eventually(t, "the second whole-host job waits", second.waits)
	still(t, "two whole-host jobs ran at once", second.started)

	first.release()
	eventually(t, "the second whole-host job starts after the first", second.started)
}

func TestWholeHost_AKilledJobOpensTheHostAndALivingChildKeepsItClosed(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b, c := newEngine(t, root, "a"), newEngine(t, root, "b"), newEngine(t, root, "c")

	killed := a.submitSlot(whole("bench"))
	eventually(t, "the first whole-host job starts", killed.started)

	// The second job leaves a child that waits for the release after the shell of the job is gone.
	child := "(" + exectest.LoopUntil("test -e "+filepath.Join(root, "release-b")) + ") & touch " + filepath.Join(root, "started-b") + "; wait"
	parent := b.submitCommand(whole("bench"), child)
	eventually(t, "the second whole-host job waits", parent.waits)

	killed.kill()
	eventually(t, "a killed job opens the host", parent.started)

	last := c.submit("gate", 1)
	eventually(t, "the last job waits", last.waits)

	require.NoError(t, syscall.Kill(parent.cmd.Process.Pid, syscall.SIGKILL), "only the shell of the job dies")
	require.Error(t, parent.wait())
	still(t, "a job started while a child of the whole-host job lives", last.started)
	still(t, "a job started while a child of the whole-host job lives, at a later try", last.started)

	parent.release()
	eventually(t, "the last job starts after the child ended", last.started)
}

func TestWholeHost_ACancelInTheWaitLeavesNoLockAndNoMarker(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b, c := newEngine(t, root, "a"), newEngine(t, root, "b"), newEngine(t, root, "c")

	running := a.submit("gate", 2)
	eventually(t, "the first job starts", running.started)

	alone := b.submitSlot(whole("bench"))
	eventually(t, "the whole-host job waits", alone.waits)

	require.NoError(t, syscall.Kill(-alone.cmd.Process.Pid, syscall.SIGTERM))
	require.Error(t, alone.wait(), "a canceled job does not end with success")
	assert.False(t, alone.waits(), "a canceled job leaves no marker")

	later := c.submit("gate", 2)
	eventually(t, "a later job starts beside the first one", later.started)
	assert.False(t, alone.started())
}

func TestWholeHost_TheEndOfTheJobKeepsTheDrainOfAPerson(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b := newEngine(t, root, "a"), newEngine(t, root, "b")

	alone := a.submitSlot(whole("bench"))
	eventually(t, "the whole-host job starts", alone.started)

	next := b.submit("gate", 1)
	eventually(t, "the next job waits", next.waits)

	require.NoError(t, os.WriteFile(a.drainFile(), []byte("2026-12-27T09:10:00Z ana@desk kernel update\n"), 0o600))
	alone.release()
	require.NoError(t, alone.wait())

	still(t, "a job started on a drained host", next.started)
	still(t, "a job started on a drained host at a later try", next.started)
	assert.FileExists(t, a.drainFile())
}

func TestWholeHost_AWaitingJobStartsNothingOnADrainedHost(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b := newEngine(t, root, "a"), newEngine(t, root, "b")

	running := a.submit("gate", 1)
	eventually(t, "the first job starts", running.started)

	alone := b.submitSlot(whole("bench"))
	eventually(t, "the whole-host job waits", alone.waits)

	require.NoError(t, os.WriteFile(a.drainFile(), nil, 0o600))
	running.release()
	require.NoError(t, running.wait())
	still(t, "the whole-host job started on a drained host", alone.started)
	still(t, "the whole-host job started on a drained host at a later try", alone.started)

	require.NoError(t, os.Remove(a.drainFile()))
	eventually(t, "the whole-host job starts after the drain ended", alone.started)
}

func TestReadHost_AReservedHostNamesTheJobAndTheWaitForTheHost(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	root := t.TempDir()
	a, b := newEngine(t, root, "a"), newEngine(t, root, "b")

	running := a.submit("gate", 1)
	eventually(t, "the first job starts", running.started)
	assert.Equal(t, model.WholeHostUse{}, readRoot(t, root).Whole, "a job beside others takes no whole host")

	alone := b.submitSlot(whole("bench"))
	eventually(t, "the whole-host job waits", alone.waits)
	assert.Equal(t, model.WholeHostUse{Waiting: true, Unit: alone.unit}, readRoot(t, root).Whole)

	running.release()
	eventually(t, "the whole-host job starts", alone.started)
	assert.Equal(t, model.WholeHostUse{Held: true, Unit: alone.unit}, readRoot(t, root).Whole)

	// The name in the lock file is data of the host, so a text that names no job unit is not shown.
	require.NoError(t, os.WriteFile(filepath.Join(root, ".beehest", host.SlotsFolder, host.WholeLock), []byte("$(touch x)\n\x1b[31m"), 0o600))
	assert.Equal(t, model.WholeHostUse{Held: true}, readRoot(t, root).Whole)

	alone.release()
	require.NoError(t, alone.wait())
	assert.Equal(t, model.WholeHostUse{}, readRoot(t, root).Whole, "the end of the job opens the host")
}
