//go:build live

package ssh_test

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
)

// noStop is a link to this machine on which no `systemctl --user stop` of a unit works, as for a program that no signal ends. down drops every call.
type noStop struct{ down bool }

// here is the link to this machine with the systemd of the user.
func here() localRunner { return localRunner{runtime: os.Getenv("XDG_RUNTIME_DIR")} }

func (l noStop) Run(ctx context.Context, args []string) model.CommandResult {
	if l.down {
		return model.CommandResult{ExitCode: 255, Stderr: "ssh: no route"}
	}

	if at := slices.Index(args, "--"); args[at+2] == "systemctl" && slices.Contains(args, "stop") {
		return model.CommandResult{}
	}

	return here().Run(ctx, args)
}

// place is a work root on this machine with real units of systemd and real locks.
type place struct {
	t    *testing.T
	root string
	tag  string
}

func newPlace(t *testing.T) place {
	t.Helper()

	if os.Getenv("BEEHEST_LIVE_SYSTEMD") == "" {
		t.Skip("set BEEHEST_LIVE_SYSTEMD=1 to run against the systemd of this machine")
	}

	return place{t: t, root: t.TempDir(), tag: strconv.FormatInt(time.Now().UnixNano(), 36)}
}

// host is an engine on the place over the link. The name of its units ends in name.
func (p place) host(link interface {
	Run(ctx context.Context, args []string) model.CommandResult
}, name string, opts ...ssh.Option,
) *ssh.Host {
	p.t.Helper()

	cfg := model.HostConfig{
		Provider: ssh.Name, MaxRun: 2 * time.Minute, StaleMinutes: 5, StopLimit: 3 * time.Second,
		Block: model.NewBlock("test", []model.BlockEntry{model.TextEntry(ssh.BlockWorkRoot, p.root)}),
	}
	clock := jobwait.Clock{Poll: time.Second, Now: time.Now, Sleep: func(ctx context.Context, d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}}

	h, err := ssh.New("localhost", cfg, link, append(opts, ssh.WithClock(clock), ssh.WithBank(func(context.Context) error { return nil }),
		ssh.WithNonce(func() string { return "livetest" + p.tag + name }))...)
	require.NoError(p.t, err)

	return h
}

// submit starts a job that ignores SIGTERM and writes a beat each 200 ms for so many beats. The unit is stopped at the end of the test.
func (p place) submit(h *ssh.Host, name string, slot model.Slot, beats int) model.JobID {
	p.t.Helper()

	command := "trap '' TERM; i=0; while [ $i -lt " + strconv.Itoa(beats) + " ]; do date +%s%N >> " + p.beats(name) + "; i=$((i+1)); sleep 0.2; done"

	id, err := h.Submit(p.t.Context(), model.JobSpec{Name: "live", Command: command, Slot: slot})
	require.NoError(p.t, err)

	p.t.Cleanup(func() {
		ctx := context.WithoutCancel(p.t.Context())
		_ = exec.CommandContext(ctx, "systemctl", "--user", "kill", "-s", "KILL", string(id)).Run() //nolint:errcheck // a unit that ended is gone
		_ = exec.CommandContext(ctx, "systemctl", "--user", "stop", string(id)).Run()               //nolint:errcheck // a unit that ended is gone
		_ = exec.CommandContext(ctx, "systemctl", "--user", "reset-failed", string(id)).Run()       //nolint:errcheck // only a killed unit stays as failed

		left, err := exec.CommandContext(ctx, "systemctl", "--user", "show", "-p", "LoadState", "--value", string(id)).Output()
		assert.NoError(p.t, err)
		assert.Equal(p.t, "not-found", strings.TrimSpace(string(left)), "the test leaves no unit on the machine")
	})

	return id
}

func (p place) beats(name string) string { return filepath.Join(p.root, "beats-"+name) }

func (p place) started(name string) bool { return exists(p.beats(name)) }

// span is the first and the last beat of the job, in nanoseconds.
func (p place) span(name string) (first, last int64) {
	p.t.Helper()

	text, err := os.ReadFile(p.beats(name))
	require.NoError(p.t, err)

	lines := strings.Fields(string(text))
	first, err = strconv.ParseInt(lines[0], 10, 64)
	require.NoError(p.t, err)
	last, err = strconv.ParseInt(lines[len(lines)-1], 10, 64)
	require.NoError(p.t, err)

	return first, last
}

// waitsWith asserts that the job of waiter goes on waiting, that the status of the host names holder and the command that frees the place, and that the job did not start.
func (p place) waitsWith(h *ssh.Host, waiter model.JobID, name string, holder model.JobID) {
	p.t.Helper()

	want := []string{"job " + string(holder) + " (canceled)", "systemctl --user stop ", string(holder)}
	p.says(h, waiter, want...)
	assert.False(p.t, p.started(name), "the job started beside the canceled one")
}

// says waits until the status of the host says each part about the job of waiter.
func (p place) says(h *ssh.Host, waiter model.JobID, parts ...string) {
	p.t.Helper()

	var last []host.JobWait

	assert.Eventually(p.t, func() bool {
		reading := host.ReadHosts(p.t.Context(), []host.Declared{{Name: "live", Provider: ssh.Name, Reader: h}}, time.Now, 20*time.Second)[0]
		if reading.Figures == nil {
			return false // the host gave no reading
		}

		last = reading.Waits
		for _, wait := range last {
			if wait.Job == string(waiter) && !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(wait.Text, part) }) {
				return true
			}
		}

		return false
	}, 15*time.Second, 500*time.Millisecond)
	require.False(p.t, p.t.Failed(), "the status says %v, and not %v", last, parts)
}

// TestLiveHeld_AJobNeverRunsBesideACanceledOneThatIgnoresSIGTERM is the green control: the kernel keeps the place until systemd killed the last process.
func TestLiveHeld_AJobNeverRunsBesideACanceledOneThatIgnoresSIGTERM(t *testing.T) {
	p := newPlace(t)
	h := p.host(here(), "a")
	slot := model.Slot{Class: "gate", Count: 1}

	old := p.submit(h, "a", slot, 600)
	eventually(t, "the first job starts", func() bool { return p.started("a") })

	next := p.host(here(), "b")
	id := p.submit(next, "b", slot, 5)

	require.NoError(t, h.Cancel(t.Context(), old), "the stop of systemd returns after the end of the last process")

	require.Eventually(t, func() bool { return p.started("b") }, 60*time.Second, 200*time.Millisecond, "the job gets the place after the end of the first one")

	state, err := next.Wait(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, model.JobSucceeded, state)

	_, last := p.span("a")
	first, _ := p.span("b")
	assert.Less(t, last, first, "the two jobs ran at the same time")
}

// TestLiveHeld_AJobThatNoSignalEndsKeepsItsPlaceAndTheNextJobSaysWho covers a slot, the only one and each one of several, and the whole host on both sides.
func TestLiveHeld_AJobThatNoSignalEndsKeepsItsPlaceAndTheNextJobSaysWho(t *testing.T) {
	one := model.Slot{Class: "gate", Count: 1}

	for name, slots := range map[string][2]model.Slot{
		"one_slot":                         {one, one},
		"a_whole_host_job_after_a_gate":    {one, whole("bench")},
		"a_gate_after_a_whole_host_job":    {whole("bench"), one},
		"a_whole_host_job_after_another":   {whole("bench"), whole("bench")},
		"another_class_after_whole_host":   {whole("bench"), {Class: "mutation", Count: 2}},
		"a_job_with_no_slot_after_a_whole": {whole("bench"), {}},
		"a_whole_host_job_after_no_slot":   {{}, whole("bench")},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlace(t)
			h := p.host(noStop{}, "a")

			old := p.submit(h, "a", slots[0], 600)
			eventually(t, "the first job starts", func() bool { return p.started("a") })
			require.Error(t, h.Cancel(t.Context(), old))

			// Another host value holds nothing of the first one, as an engine that started again.
			next := p.host(here(), "b")
			p.waitsWith(next, p.submit(next, "b", slots[1], 5), "b", old)
		})
	}
}

func TestLiveHeld_AFreeSlotOfTheClassIsStillTaken(t *testing.T) {
	p := newPlace(t)
	h := p.host(noStop{}, "a")
	slot := model.Slot{Class: "gate", Count: 2}

	old := p.submit(h, "a", slot, 600)
	eventually(t, "the first job starts", func() bool { return p.started("a") })
	require.Error(t, h.Cancel(t.Context(), old))

	second := p.host(here(), "b")
	live := p.submit(second, "b", slot, 60)
	eventually(t, "the second slot is free", func() bool { return p.started("b") })

	third := p.host(here(), "c")
	id := p.submit(third, "c", slot, 5)

	state, err := third.Wait(t.Context(), id)
	require.NoError(t, err, "the job waits for the slot of the live job and not for that of the canceled one")
	assert.Equal(t, model.JobSucceeded, state)

	_, last := p.span("b")
	first, _ := p.span("c")
	assert.Less(t, last, first)

	_, err = second.Wait(t.Context(), live)
	require.NoError(t, err)
}

// TestLiveHeld_TheReadNamesTheJobThatHoldsASlot covers the lock of a real job: the flock program that took it ended at once.
func TestLiveHeld_TheReadNamesTheJobThatHoldsASlot(t *testing.T) {
	p := newPlace(t)
	h := p.host(here(), "a")

	id := p.submit(h, "a", model.Slot{Class: "gate", Count: 1}, 100)
	eventually(t, "the job starts", func() bool { return p.started("a") })

	load, err := h.ReadLoad(t.Context())
	require.NoError(t, err)
	require.Len(t, load.Held, 1)
	assert.Equal(t, string(id), strings.TrimSuffix(load.Held[0].Unit, ".service"))
	assert.False(t, load.Held[0].Canceled)
}

// lockedLog is a log that a test reads while the wait writes it.
type lockedLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.text.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.text.String()
}

// TestLiveHeld_TheLogOfAWaitingJobNamesTheHolder covers the poll of a real host: it reads the marker of the waiting job.
func TestLiveHeld_TheLogOfAWaitingJobNamesTheHolder(t *testing.T) {
	p := newPlace(t)
	slot := model.Slot{Class: "gate", Count: 1}

	holder := p.submit(p.host(here(), "a"), "a", slot, 100)
	eventually(t, "the job starts", func() bool { return p.started("a") })

	var logged lockedLog

	h := p.host(here(), "b", ssh.WithLogger(slog.New(slog.NewTextHandler(&logged, nil))))
	waiter := p.submit(h, "b", slot, 1)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		defer close(done)

		_, _ = h.Wait(ctx, waiter) //nolint:errcheck // the test ends the wait with the cancel
	}()

	defer func() {
		cancel()
		<-done
	}()

	eventually(t, "the log names the holder", func() bool {
		return strings.Contains(logged.String(), "job "+string(holder)+" has the place")
	})
}

// TestLiveHeld_TheReadDoesNotNameAJobThatOnlyHasTheSlotFileOpen covers a job that waits: it has the file open for each try and holds no lock.
func TestLiveHeld_TheReadDoesNotNameAJobThatOnlyHasTheSlotFileOpen(t *testing.T) {
	p := newPlace(t)
	h := p.host(here(), "a")
	file := filepath.Join(p.root, ".beehest", "slots", "gate", "1.lock")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	// The unit starts before the job, so its process comes first in the read.
	opener := "beehest-opener" + p.tag
	require.NoError(t, exec.CommandContext(t.Context(), "systemd-run", "--user", "--quiet", "--collect", "--unit="+opener, "--",
		"sh", "-c", `exec 9>>"$0"; : >"$1"; exec sleep 60`, file, p.beats("opener")).Run())
	t.Cleanup(func() {
		assert.NoError(t, exec.CommandContext(context.WithoutCancel(t.Context()), "systemctl", "--user", "stop", opener).Run())
	})
	eventually(t, "the file is open", func() bool { return p.started("opener") })

	id := p.submit(h, "a", model.Slot{Class: "gate", Count: 1}, 100)
	eventually(t, "the job starts", func() bool { return p.started("a") })

	load, err := h.ReadLoad(t.Context())
	require.NoError(t, err)
	require.Len(t, load.Held, 1)
	assert.Equal(t, string(id), strings.TrimSuffix(load.Held[0].Unit, ".service"))
}

func TestLiveHeld_AClassWithEverySlotHeldByCanceledJobsNamesEachOfThem(t *testing.T) {
	p := newPlace(t)
	slot := model.Slot{Class: "gate", Count: 2}

	var old []string

	for _, name := range []string{"a", "b"} {
		h := p.host(noStop{}, name)
		id := p.submit(h, name, slot, 600)
		eventually(t, "the job starts", func() bool { return p.started(name) })
		require.Error(t, h.Cancel(t.Context(), id))

		old = append(old, "job "+string(id)+" (canceled)")
	}

	next := p.host(here(), "c")
	p.says(next, p.submit(next, "c", slot, 5), append(old, "have the places")...)
	assert.False(t, p.started("c"))
}

// TestLiveHeld_TheCommandOfTheTextFreesThePlace runs the command that the text names. The waiting job then starts with no other call.
func TestLiveHeld_TheCommandOfTheTextFreesThePlace(t *testing.T) {
	p := newPlace(t)
	h := p.host(noStop{}, "a")
	slot := model.Slot{Class: "gate", Count: 1}

	old := p.submit(h, "a", slot, 600)
	eventually(t, "the first job starts", func() bool { return p.started("a") })
	require.Error(t, h.Cancel(t.Context(), old))

	next := p.host(here(), "b")
	id := p.submit(next, "b", slot, 5)
	p.waitsWith(next, id, "b", old)

	require.NoError(t, exec.CommandContext(t.Context(), "systemctl", "--user", "stop", string(old)).Run())

	state, err := next.Wait(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, model.JobSucceeded, state)

	_, last := p.span("a")
	first, _ := p.span("b")
	assert.Less(t, last, first)
}

// TestLiveHeld_ADrainHidesNoHeldPlace shows both texts in turn: the drain, and after a person ends it the holder of the place.
func TestLiveHeld_ADrainHidesNoHeldPlace(t *testing.T) {
	p := newPlace(t)
	h := p.host(noStop{}, "a")
	slot := model.Slot{Class: "gate", Count: 1}

	old := p.submit(h, "a", slot, 600)
	eventually(t, "the first job starts", func() bool { return p.started("a") })
	require.Error(t, h.Cancel(t.Context(), old))

	next := p.host(here(), "b")
	id := p.submit(next, "b", slot, 5)

	// A drained host refuses a new job at the submit, so the job is there before the drain.
	drain := filepath.Join(p.root, ".beehest", host.DrainMarker)
	require.NoError(t, os.WriteFile(drain, nil, 0o600))
	p.says(next, id, "waits for the end of the drain")

	require.NoError(t, os.Remove(drain))
	p.waitsWith(next, id, "b", old)
}

// TestLiveHeld_AStopThatNeverReachedTheHostLeavesTheJobInItsPlace shows the row of a host that does not answer: the job stays in its place, and no marker says that it is canceled.
func TestLiveHeld_AStopThatNeverReachedTheHostLeavesTheJobInItsPlace(t *testing.T) {
	p := newPlace(t)
	slot := model.Slot{Class: "gate", Count: 1}

	old := p.submit(p.host(here(), "a"), "a", slot, 40)
	eventually(t, "the first job starts", func() bool { return p.started("a") })
	require.Error(t, p.host(noStop{down: true}, "a").Cancel(t.Context(), old), "the host does not answer")

	next := p.host(here(), "b")
	id := p.submit(next, "b", slot, 5)

	state, err := next.Wait(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, model.JobSucceeded, state)

	_, last := p.span("a")
	first, _ := p.span("b")
	assert.Less(t, last, first)

	left, err := filepath.Glob(filepath.Join(p.root, ".beehest", "*.canceled"))
	require.NoError(t, err)
	assert.Empty(t, slices.DeleteFunc(left, func(f string) bool { return !strings.Contains(f, string(old)) }))
}
