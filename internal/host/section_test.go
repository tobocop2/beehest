package host_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

var (
	errLinkDown = errors.New("ssh: connection refused")
	readAt      = time.Date(2026, time.December, 8, 9, 30, 0, 0, time.UTC)
)

// fakeReader answers ReadHost with the values it holds, and counts the calls.
type fakeReader struct {
	status  model.HostStatus
	load    model.HostLoad
	readErr error
	called  atomic.Int32
}

func (f *fakeReader) ReadHost(context.Context) (model.HostStatus, model.HostLoad, error) {
	f.called.Add(1)

	return f.status, f.load, f.readErr
}

// gauge counts the readers that wait at once and keeps the highest count.
type gauge struct {
	mu            sync.Mutex
	waiting, peak int
}

func (g *gauge) enter() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.waiting++
	g.peak = max(g.peak, g.waiting)
}

func (g *gauge) leave() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.waiting--
}

func (g *gauge) highest() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.peak
}

// hangingReader blocks until its context ends, and tells the gauge that it waits.
type hangingReader struct{ in *gauge }

func (h hangingReader) ReadHost(ctx context.Context) (model.HostStatus, model.HostLoad, error) {
	h.in.enter()
	defer h.in.leave()

	<-ctx.Done()

	return model.HostStatus{}, model.HostLoad{}, ctx.Err()
}

func declared(name string, reader host.Reader) host.Declared {
	return host.Declared{
		Name: name, Provider: "ssh", Reader: reader,
		Caps: map[string]int{model.DefaultClass: 3, model.GateClass: 1},
	}
}

func readOne(t *testing.T, one host.Declared) host.Reading {
	t.Helper()

	got := host.ReadHosts(t.Context(), []host.Declared{one}, func() time.Time { return readAt }, time.Second)
	require.Len(t, got, 1)

	return got[0]
}

func TestReadHosts_ShowsTheFiguresAndTheSlotUseOfAnAnsweredHost(t *testing.T) {
	t.Parallel()

	load := reading(2.04, 2, model.DefaultClass, model.DefaultClass, "unknown")
	load.Five, load.Fifteen = 0.30, 0.25
	load.Disk = model.DiskReading{FreeBytes: 41 << 30, Readable: true}
	load.Held[0].Unit = "beehest-job-a"
	load.Pressure, load.PressureKnown = 3.5, true

	got := readOne(t, declared("acc1209", &fakeReader{status: model.HostStatus{State: model.HostUp}, load: load}))

	assert.Equal(t, "acc1209", got.Name)
	assert.Equal(t, model.HostProvider("ssh"), got.Provider)
	assert.Equal(t, "up", got.State)
	assert.Equal(t, host.VerdictBusy, got.Verdict)
	assert.Equal(t, readAt, got.ReadAt)
	require.NotNil(t, got.Figures)
	assert.Equal(t, host.LoadAverages{One: 2.04, Five: 0.30, Fifteen: 0.25}, got.Load)
	assert.Equal(t, 4, got.Cores)
	assert.Equal(t, 2, got.Waiting)
	assert.Equal(t, uint64(41<<30), got.DiskFreeBytes)
	require.NotNil(t, got.MemoryPressure)
	assert.InDelta(t, 3.5, *got.MemoryPressure, 0)
	assert.Equal(t, []host.SlotUse{
		{Class: model.DefaultClass, Cap: 3, Taken: 2, Jobs: []string{"beehest-job-a"}},
		{Class: model.GateClass, Cap: 1, Taken: 0, Jobs: []string{}},
	}, got.Slots, "a holder with no unit counts as taken and has no job name; a class with no cap is not shown")
}

func TestReadHosts_OmitsThePressureOfAHostWithNoPressureFile(t *testing.T) {
	t.Parallel()

	got := readOne(t, declared("h", &fakeReader{status: model.HostStatus{State: model.HostUp}, load: reading(0.1, 0)}))

	assert.Nil(t, got.MemoryPressure)
	assert.Equal(t, host.VerdictIdle, got.Verdict)
}

func TestReadHosts_PassesTheLimitsAndTheStateToTheVerdict(t *testing.T) {
	t.Parallel()

	draining := declared("d", &fakeReader{status: model.HostStatus{State: model.HostDraining}, load: reading(0.1, 0)})
	assert.Equal(t, host.VerdictDraining, readOne(t, draining).Verdict)

	limited := declared("l", &fakeReader{status: model.HostStatus{State: model.HostUp}, load: reading(1.2, 0)})
	limited.Limits = host.Admission{TargetLoad: 0.2}
	assert.Equal(t, host.VerdictOverloaded, readOne(t, limited).Verdict)
}

func TestReadHosts_AnAbsentHostIsUnreadableAndIsNotReadForItsLoad(t *testing.T) {
	t.Parallel()

	reader := &fakeReader{status: model.HostStatus{State: model.HostAbsent}, load: reading(0.1, 0)}

	got := readOne(t, declared("gone", reader))

	assert.Equal(t, host.VerdictUnreadable, got.Verdict, "an absent host that has a reading never reads as idle")
	assert.Equal(t, "absent", got.State)
	assert.Nil(t, got.Figures, "an absent host shows no figure, even when its reader gives a load")
}

func TestReadHosts_AFailedCallIsUnreadableWithTheReasonOfTheCall(t *testing.T) {
	t.Parallel()

	got := readOne(t, declared("h", &fakeReader{readErr: errLinkDown}))

	assert.Equal(t, host.VerdictUnreadable, got.Verdict)
	assert.Equal(t, host.StateUnreadable, got.State)
	assert.Equal(t, "the read failed: ssh: connection refused", got.Error)
	assert.Nil(t, got.Figures)
}

func TestReadHosts_AHostThatCannotBeBuiltIsUnreadableWithTheReasonAndIsNotRead(t *testing.T) {
	t.Parallel()

	reader := &fakeReader{}
	one := declared("h", reader)
	one.BuildErr = errLinkDown

	got := readOne(t, one)

	assert.Equal(t, host.VerdictUnreadable, got.Verdict)
	assert.Equal(t, host.StateUnreadable, got.State)
	assert.Equal(t, "the host cannot be built: ssh: connection refused", got.Error)
	assert.Nil(t, got.Figures)
	assert.Zero(t, reader.called.Load(), "a host that cannot be built is not read")
}

func TestReadHosts_ReadsEachHostWithOneCall(t *testing.T) {
	t.Parallel()

	first := &fakeReader{status: model.HostStatus{State: model.HostUp}, load: reading(0.1, 0)}
	second := &fakeReader{status: model.HostStatus{State: model.HostDraining}, load: reading(0.1, 0)}

	got := host.ReadHosts(t.Context(), []host.Declared{declared("a", first), declared("b", second)}, time.Now, time.Second)

	require.Len(t, got, 2)
	assert.Equal(t, int32(1), first.called.Load())
	assert.Equal(t, int32(1), second.called.Load())
}

func TestReadHosts_AHostWithNoReaderIsNotApplicable(t *testing.T) {
	t.Parallel()

	got := readOne(t, declared("cluster", nil))

	assert.Equal(t, host.VerdictNotApplicable, got.Verdict)
	assert.Empty(t, got.State)
	assert.Nil(t, got.Figures)
	assert.Equal(t, readAt, got.ReadAt)
}

func TestReadHosts_ReadsDeadHostsAtOnceAndEndsInOneTimeout(t *testing.T) {
	t.Parallel()

	const dead = 5

	in := &gauge{}

	hosts := make([]host.Declared, 0, dead)
	for range dead {
		hosts = append(hosts, declared("dead", hangingReader{in: in}))
	}

	got := host.ReadHosts(t.Context(), hosts, func() time.Time { return readAt }, 50*time.Millisecond)

	require.Len(t, got, dead)
	assert.Equal(t, dead, in.highest(), "every host is in flight at the same time, so N dead hosts cost one timeout")

	for _, each := range got {
		assert.Equal(t, host.VerdictUnreadable, each.Verdict)
		assert.Equal(t, "no answer in 50ms", each.Error)
	}
}

func TestReadHosts_KeepsTheOrderOfTheHosts(t *testing.T) {
	t.Parallel()

	idle := &fakeReader{status: model.HostStatus{State: model.HostUp}, load: reading(0.1, 0)}

	got := host.ReadHosts(t.Context(), []host.Declared{declared("b", idle), declared("a", nil)}, time.Now, time.Second)

	require.Len(t, got, 2)
	assert.Equal(t, "b", got[0].Name)
	assert.Equal(t, "a", got[1].Name)
}

func TestHostReading_JSONNamesTheFieldsOfTheRuling(t *testing.T) {
	t.Parallel()

	load := reading(0.5, 0)
	load.Pressure, load.PressureKnown = 1, true

	answered, err := json.Marshal(readOne(t, declared("h", &fakeReader{status: model.HostStatus{State: model.HostUp}, load: load})))
	require.NoError(t, err)

	assert.JSONEq(t, `{"name":"h","provider":"ssh","state":"up","verdict":"idle","read_at":"2026-12-08T09:30:00Z",
		"load":{"one":0.5,"five":0,"fifteen":0},"cores":4,"memory_pressure":1,"disk_free_bytes":0,"waiting":0,
		"slots":[{"class":"default","cap":3,"taken":0,"jobs":[]},{"class":"gate","cap":1,"taken":0,"jobs":[]}]}`, string(answered))

	silent, err := json.Marshal(readOne(t, declared("h", &fakeReader{readErr: errLinkDown})))
	require.NoError(t, err)

	assert.JSONEq(t, `{"name":"h","provider":"ssh","state":"unreadable","verdict":"unreadable","read_at":"2026-12-08T09:30:00Z",
		"error":"the read failed: ssh: connection refused"}`, string(silent))
}

func TestReadHosts_TheReadingShowsTheDrainAndTheJobThatHasTheWholeHost(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, time.December, 27, 9, 10, 0, 0, time.UTC)

	for name, tc := range map[string]struct {
		load  model.HostLoad
		drain *host.Drain
		whole *host.WholeHost
	}{
		"neither": {},
		"a drain of a person": {
			load:  model.HostLoad{Draining: true, Drain: model.DrainNote{Since: since, By: "ana@desk", Reason: "disk"}},
			drain: &host.Drain{By: "ana@desk", Since: &since, Reason: "disk", Text: `drained by ana@desk since 2026-12-27 09:10 UTC: "disk"`},
		},
		"a drain with no record": {load: model.HostLoad{Draining: true}, drain: &host.Drain{Text: "drained, with no name on record"}},
		"a job has the host":     {load: model.HostLoad{Whole: model.WholeHostUse{Held: true, Unit: "beehest-a"}}, whole: &host.WholeHost{Job: "beehest-a"}},
		"a job waits for it":     {load: model.HostLoad{Whole: model.WholeHostUse{Waiting: true}}, whole: &host.WholeHost{Waiting: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.load.Cores = 4
			tc.load.Disk = model.DiskReading{FreeBytes: 1 << 30, Readable: true}
			reader := &fakeReader{status: model.HostStatus{State: model.HostUp}, load: tc.load}

			got := host.ReadHosts(t.Context(), []host.Declared{{Name: "box", Provider: "ssh", Reader: reader}}, func() time.Time { return readAt }, time.Minute)

			require.Len(t, got, 1)
			require.NotNil(t, got[0].Figures)
			assert.Equal(t, tc.drain, got[0].Drain)
			assert.Equal(t, tc.whole, got[0].WholeHost)
		})
	}
}
