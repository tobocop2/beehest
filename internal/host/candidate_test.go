package host_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

var errNoLoad = errors.New("the load text does not parse")

// loadHost is a host whose provider reads its load.
type loadHost struct {
	*stubHost
	*fakeReader
}

// upWith is a host that is up with 60 GB free and has the load.
func upWith(load model.HostLoad) loadHost {
	status := model.HostStatus{State: model.HostUp, Disk: model.DiskReading{FreeBytes: 60 * gb, Readable: true}}

	return loadHost{&stubHost{status: status}, &fakeReader{status: status, load: load}}
}

// candidateOf reads one host with the limits.
func candidateOf(t *testing.T, h host.Host, limits host.Admission) host.Candidate {
	t.Helper()

	read := host.ReadCandidates(t.Context(), []host.Asked{{Name: "h", Host: h, Limits: limits}}, time.Minute)
	require.Len(t, read, 1)
	assert.Equal(t, "h", read[0].Name)

	return read[0]
}

func TestReadCandidates_OnlyAnUpHostWithItsDiskFloorIsReady(t *testing.T) {
	t.Parallel()

	roomy := model.DiskReading{FreeBytes: 60 * gb, Readable: true}

	tests := map[string]struct {
		status model.HostStatus
		want   bool
	}{
		"up with space":   {model.HostStatus{State: model.HostUp, Disk: roomy}, true},
		"absent":          {model.HostStatus{State: model.HostAbsent, Disk: roomy}, false},
		"draining":        {model.HostStatus{State: model.HostDraining, Disk: roomy}, false},
		"under the floor": {model.HostStatus{State: model.HostUp, Disk: model.DiskReading{FreeBytes: 49 * gb, Readable: true}}, false},
		"unreadable disk": {model.HostStatus{State: model.HostUp, Disk: model.DiskReading{FreeBytes: 900 * gb}}, false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plain, reader := &stubHost{status: tt.status}, loadHost{&stubHost{}, &fakeReader{status: tt.status}}

			for kind, h := range map[string]host.Host{
				"floor":             host.WithDiskFloor(plain, 50),
				"wait and teardown": host.WithDiskWait(&tearing{stubHost: plain}, 50, time.Hour, time.Hour, host.NewFleet()),
				"a load reader":     host.WithDiskFloor(reader, 50),
			} {
				got := candidateOf(t, h, host.Admission{})
				require.NoError(t, got.Err, kind)
				assert.Equal(t, tt.want, got.Ready, kind)
			}
		})
	}
}

func TestReadCandidates_AHostWithNoFloorIsReadyWhenItIsUp(t *testing.T) {
	t.Parallel()

	assert.True(t, candidateOf(t, &stubHost{status: model.HostStatus{State: model.HostUp}}, host.Admission{}).Ready)
	assert.False(t, candidateOf(t, &stubHost{status: model.HostStatus{State: model.HostDraining}}, host.Admission{}).Ready)
}

func TestReadCandidates_AStatusThatFailsIsAnErrorWithItsCause(t *testing.T) {
	t.Parallel()

	for name, h := range map[string]host.Host{
		"plain":   &stubHost{statusErr: errDown},
		"floored": host.WithDiskFloor(&stubHost{statusErr: errDown}, 50),
		"reader":  loadHost{&stubHost{statusErr: errDown}, &fakeReader{readErr: errNoLoad}},
	} {
		got := candidateOf(t, h, host.Admission{})
		require.ErrorIs(t, got.Err, errDown, name)
		assert.False(t, got.Ready, name)
	}
}

func TestReadCandidates_AHostWhoseLoadCannotBeReadIsReadyWithNoLoad(t *testing.T) {
	t.Parallel()

	h := upWith(model.HostLoad{One: 9, Cores: 1})
	h.readErr = errNoLoad

	got := candidateOf(t, host.WithDiskFloor(h, 50), host.Admission{TargetLoad: 1})

	assert.True(t, got.Ready, "the host is up")
	assert.False(t, got.LoadKnown)
	assert.False(t, got.Over)
	require.ErrorIs(t, got.Err, errNoLoad, "the caller can say why the load is missing")
}

func TestReadCandidates_AProviderWithNoLoadReadingOrAHostWithNoKnownCoresHasNoLoad(t *testing.T) {
	t.Parallel()

	for name, h := range map[string]host.Host{
		"no reading":       &stubHost{status: model.HostStatus{State: model.HostUp}},
		"no known core":    upWith(model.HostLoad{One: 7}),
		"wrapped provider": host.WithDiskFloor(&stubHost{status: upWith(model.HostLoad{}).stubHost.status}, 50),
	} {
		got := candidateOf(t, h, host.Admission{TargetLoad: 0.5})
		require.NoError(t, got.Err, name)
		assert.True(t, got.Ready, name)
		assert.False(t, got.LoadKnown, name)
		assert.False(t, got.Over, name)
	}
}

func TestReadCandidates_AHostIsOverOnlyALimitThatItSets(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		load   model.HostLoad
		limits host.Admission
		want   bool
	}{
		"no limit is never passed":           {model.HostLoad{One: 24, Cores: 8, Pressure: 99, PressureKnown: true}, host.Admission{}, false},
		"over the load":                      {model.HostLoad{One: 9, Cores: 8}, host.Admission{TargetLoad: 1}, true},
		"at the load":                        {model.HostLoad{One: 8, Cores: 8}, host.Admission{TargetLoad: 1}, false},
		"over the pressure":                  {model.HostLoad{Cores: 8, Pressure: 41, PressureKnown: true}, host.Admission{MaxPressure: 40}, true},
		"at the pressure":                    {model.HostLoad{Cores: 8, Pressure: 40, PressureKnown: true}, host.Admission{MaxPressure: 40}, false},
		"a pressure that the host has not":   {model.HostLoad{Cores: 8, Pressure: 90}, host.Admission{MaxPressure: 40}, false},
		"over the pressure, with no core":    {model.HostLoad{Pressure: 90, PressureKnown: true}, host.Admission{MaxPressure: 40, TargetLoad: 1}, true},
		"a load with the limit of the other": {model.HostLoad{One: 24, Cores: 8}, host.Admission{MaxPressure: 40}, false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, candidateOf(t, upWith(tt.load), tt.limits).Over)
		})
	}
}

func TestReadCandidates_CarriesTheLoadPerCoreTheReservationAndTheHeldGateSlots(t *testing.T) {
	t.Parallel()

	held := []model.SlotHolder{{Class: model.GateClass}, {Class: "mutation"}, {Class: model.GateClass}}

	got := candidateOf(t, upWith(model.HostLoad{One: 8, Cores: 32, Held: held}), host.Admission{})
	assert.InDelta(t, 0.25, got.Load, 0)
	assert.True(t, got.LoadKnown)
	assert.Equal(t, 2, got.Gates)
	assert.False(t, got.Reserved)

	assert.True(t, candidateOf(t, upWith(model.HostLoad{Cores: 1, Whole: model.WholeHostUse{Held: true}}), host.Admission{}).Reserved, "a job has the whole host")
	assert.True(t, candidateOf(t, upWith(model.HostLoad{Cores: 1, Whole: model.WholeHostUse{Waiting: true}}), host.Admission{}).Reserved, "a job waits for the whole host")
}

func TestReadCandidates_AHostThatWasNotBuiltIsNotReady(t *testing.T) {
	t.Parallel()

	read := host.ReadCandidates(t.Context(), []host.Asked{{Name: "none"}, {Name: "broken", Err: errDown}}, time.Minute)

	assert.Equal(t, []host.Candidate{{Name: "none"}, {Name: "broken", Err: errDown}}, read)
}

// silentHost answers no call before its context ends.
type silentHost struct{ *stubHost }

func (silentHost) Status(ctx context.Context) (model.HostStatus, error) {
	<-ctx.Done()

	return model.HostStatus{}, ctx.Err()
}

func TestReadCandidates_HostsThatDoNotAnswerEndTogetherAfterOneTimeout(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		asked := []host.Asked{{Name: "a", Host: silentHost{&stubHost{}}}, {Name: "b", Host: upWith(model.HostLoad{Cores: 1})}, {Name: "c", Host: silentHost{&stubHost{}}}}

		read := host.ReadCandidates(t.Context(), asked, 10*time.Second)

		assert.Equal(t, 10*time.Second, time.Since(start))
		require.ErrorIs(t, read[0].Err, context.DeadlineExceeded)
		assert.True(t, read[1].Ready, "a host that answers is not held back by the others")
		require.ErrorIs(t, read[2].Err, context.DeadlineExceeded)
	})
}
