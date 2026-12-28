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
}, name string,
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

	h, err := ssh.New("localhost", cfg, link, ssh.WithClock(clock), ssh.WithBank(func(context.Context) error { return nil }),
		ssh.WithNonce(func() string { return "livetest" + p.tag + name }))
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

// refused asserts that the job of waiter ends with an error that names the unit of holder and the command that frees the place, and that it never started.
func (p place) refused(h *ssh.Host, waiter model.JobID, name string, holder model.JobID) {
	p.t.Helper()

	ctx, cancel := context.WithTimeout(p.t.Context(), 25*time.Second)
	defer cancel()

	state, err := h.Wait(ctx, waiter)
	require.NoError(p.t, ctx.Err(), "the job still waits and says nothing: state %s", state)
	require.ErrorContains(p.t, err, string(holder))
	require.ErrorContains(p.t, err, "systemctl --user stop "+string(holder))
	assert.False(p.t, p.started(name), "the job started beside the canceled one")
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
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlace(t)
			h := p.host(noStop{}, "a")

			old := p.submit(h, "a", slots[0], 600)
			eventually(t, "the first job starts", func() bool { return p.started("a") })
			require.Error(t, h.Cancel(t.Context(), old))

			// Another host value holds nothing of the first one, as an engine that started again.
			next := p.host(here(), "b")
			p.refused(next, p.submit(next, "b", slots[1], 5), "b", old)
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
	assert.Zero(t, load.Held[0].CanceledFor)
}

func TestLiveHeld_AClassWithEverySlotHeldByCanceledJobsRefusesTheNextOne(t *testing.T) {
	p := newPlace(t)
	slot := model.Slot{Class: "gate", Count: 2}

	for _, name := range []string{"a", "b"} {
		h := p.host(noStop{}, name)
		id := p.submit(h, name, slot, 600)
		eventually(t, "the job starts", func() bool { return p.started(name) })
		require.Error(t, h.Cancel(t.Context(), id))
	}

	next := p.host(here(), "c")
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()

	_, err := next.Wait(ctx, p.submit(next, "c", slot, 5))
	require.NoError(t, ctx.Err(), "the job still waits and says nothing")
	require.ErrorContains(t, err, "systemctl --user stop ")
	assert.False(t, p.started("c"))
}

// TestLiveHeld_TheCommandOfTheErrorFreesThePlace runs the command that the error names, and then a job gets the place.
func TestLiveHeld_TheCommandOfTheErrorFreesThePlace(t *testing.T) {
	p := newPlace(t)
	h := p.host(noStop{}, "a")
	slot := model.Slot{Class: "gate", Count: 1}

	old := p.submit(h, "a", slot, 600)
	eventually(t, "the first job starts", func() bool { return p.started("a") })
	require.Error(t, h.Cancel(t.Context(), old))

	next := p.host(here(), "b")
	p.refused(next, p.submit(next, "b", slot, 5), "b", old)

	require.NoError(t, exec.CommandContext(t.Context(), "systemctl", "--user", "stop", string(old)).Run())

	again := p.host(here(), "c")
	state, err := again.Wait(t.Context(), p.submit(again, "c", slot, 5))
	require.NoError(t, err)
	assert.Equal(t, model.JobSucceeded, state)

	_, last := p.span("a")
	first, _ := p.span("c")
	assert.Less(t, last, first)
}

// TestLiveHeld_ADrainKeepsTheJobWaitingAndItsEndNamesTheHolder shows that a drain hides no held place: a person ends the drain, and then the job says who holds the place.
func TestLiveHeld_ADrainKeepsTheJobWaitingAndItsEndNamesTheHolder(t *testing.T) {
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
	eventually(t, "the job waits for the end of the drain", func() bool {
		text, err := os.ReadFile(filepath.Join(p.root, ".beehest", string(id)+host.WaitingSuffix))

		return err == nil && string(text) == host.WaitsForDrain+"\n"
	})

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()

	_, err := next.Wait(ctx, id)
	require.Error(t, err)
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded, "only the end of the test's own wait ends it: %v", err)
	require.NotErrorIs(t, err, host.ErrPlaceHeld, "a drain is an order of a person, so the job waits for its end")
	require.False(t, p.started("b"))

	require.NoError(t, os.Remove(drain))
	p.refused(next, id, "b", old)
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
