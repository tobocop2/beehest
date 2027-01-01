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

var errNoCleanupStart = errors.New("the host does not start the cleanup")

// cleaningHost is a host with a cleanup command. Each run gives the next answer of ends, and the last one repeats. frees is the space after a run that ended.
type cleaningHost struct {
	*stubHost

	ends     []model.Cleanup
	cleanErr error
	frees    uint64
	runs     int
	starts   int
	// during runs while the command does.
	during func()
}

func (c *cleaningHost) Cleanup(context.Context) (model.Cleanup, error) {
	c.runs++

	if c.during != nil {
		c.during()
	}

	if c.cleanErr != nil {
		return model.Cleanup{}, c.cleanErr
	}

	end := c.ends[min(c.runs, len(c.ends))-1]
	if end.State == model.CleanupEnded && c.frees > 0 {
		c.status.Disk.FreeBytes = c.frees
	}

	return end, nil
}

func (c *cleaningHost) StartCleanup(context.Context) error {
	c.starts++

	return c.cleanErr
}

// cleaning is a host with free GB of space whose cleanup ends as ends say.
func cleaning(free uint64, ends ...model.Cleanup) *cleaningHost {
	disk := model.DiskReading{FreeBytes: free * gb, Readable: true}

	return &cleaningHost{stubHost: &stubHost{status: model.HostStatus{State: model.HostUp, Disk: disk}}, ends: ends}
}

// submitTo submits one job to h behind a floor of 50 GB, with the wait for space.
func submitTo(ctx context.Context, h host.Host, wait time.Duration) error {
	_, err := host.WithDiskWait(h, 50, wait, 30*time.Second, host.NewFleet()).Submit(ctx, model.JobSpec{Name: "gate", Command: "true"})

	return err
}

func TestCleanup_AHostUnderItsFloorRunsTheCommandAndThenTakesTheJob(t *testing.T) {
	t.Parallel()

	h := cleaning(10, model.Cleanup{State: model.CleanupEnded})
	h.frees = 60 * gb

	require.NoError(t, submitTo(t.Context(), h, 0))
	assert.Equal(t, 1, h.runs, "the command ran once")
}

func TestCleanup_ACommandThatFreesNothingKeepsTheRefusalAndSaysSo(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		end  model.Cleanup
		want string
	}{
		"exit 0":    {model.Cleanup{State: model.CleanupEnded}, "host.cleanup_command ended with exit 0 and did not free enough. Read .beehest/cleanup.log on the host"},
		"exit 3":    {model.Cleanup{State: model.CleanupEnded, Exit: 3}, "host.cleanup_command ended with exit 3 and did not free enough. Read .beehest/cleanup.log on the host"},
		"stopped":   {model.Cleanup{State: model.CleanupStopped}, "host.cleanup_command was stopped before its end, after 10 minutes at the latest. Read .beehest/cleanup.log on the host"},
		"no record": {model.Cleanup{State: model.CleanupUnrecorded}, "host.cleanup_command has no result on record. The disk or the runtime folder of the host user takes no write, or the host restarted or changed its clock"},
		"busy":      {model.Cleanup{State: model.CleanupBusy}, "host.cleanup_command did not run, because a job still runs on the host. Set disk_wait_minutes to wait for it"},
		"draining":  {model.Cleanup{State: model.CleanupDrained}, "host.cleanup_command did not run, because the host is drained"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := cleaning(12, tc.end)
			err := submitTo(t.Context(), h, 0)

			require.ErrorIs(t, err, host.ErrDiskLow)
			require.ErrorContains(t, err, "12 GB free, floor 50 GB: ")
			require.ErrorContains(t, err, tc.want)
			assert.Equal(t, 1, h.runs)
		})
	}
}

func TestCleanup_AHostWithNoCommandKeepsTheRefusalOfToday(t *testing.T) {
	t.Parallel()

	want := submitTo(t.Context(), cleaning(12).stubHost, 0)
	require.ErrorIs(t, want, host.ErrDiskLow)

	require.EqualError(t, submitTo(t.Context(), cleaning(12, model.Cleanup{}), 0), want.Error())
}

func TestCleanup_AHostOverItsFloorNeverRunsTheCommand(t *testing.T) {
	t.Parallel()

	h := cleaning(60, model.Cleanup{State: model.CleanupEnded})

	require.NoError(t, submitTo(t.Context(), h, 0))
	assert.Zero(t, h.runs)
	assert.Zero(t, h.starts)
}

func TestCleanup_ADiskThatCannotBeReadRunsNothing(t *testing.T) {
	t.Parallel()

	h := cleaning(10, model.Cleanup{State: model.CleanupEnded})
	h.status.Disk.Readable = false

	require.ErrorIs(t, submitTo(t.Context(), h, time.Hour), host.ErrDiskRead)
	assert.Zero(t, h.runs)
}

func TestCleanup_AStartThatFailsKeepsTheRefusalWithTheReason(t *testing.T) {
	t.Parallel()

	h := cleaning(12)
	h.cleanErr = errNoCleanupStart

	err := submitTo(t.Context(), h, 0)
	require.ErrorIs(t, err, host.ErrDiskLow)
	require.ErrorIs(t, err, errNoCleanupStart)
	require.ErrorContains(t, err, "host.cleanup_command did not run to its end")
}

func TestCleanup_AStartThatFailsOnAHostThatHasItsSpaceBackTakesTheJob(t *testing.T) {
	t.Parallel()

	h := cleaning(12)
	h.cleanErr = errNoCleanupStart
	h.during = func() { h.status.Disk.FreeBytes = 60 * gb }

	require.NoError(t, submitTo(t.Context(), h, 0))
	assert.Equal(t, 1, h.runs)
}

func TestCleanup_ADiskThatCannotBeReadAfterTheCommandRefusesTheJob(t *testing.T) {
	t.Parallel()

	h := cleaning(12, model.Cleanup{State: model.CleanupEnded})
	h.during = func() { h.status.Disk.Readable = false }

	require.ErrorIs(t, submitTo(t.Context(), h, time.Hour), host.ErrDiskRead)
	assert.Equal(t, 1, h.runs)
}

func TestCleanup_AHostWithAJobIsAskedAgainAtEachPollOfTheWait(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		busy := model.Cleanup{State: model.CleanupBusy}
		h := cleaning(10, busy, busy, model.Cleanup{State: model.CleanupEnded})
		h.frees = 60 * gb
		start := time.Now()

		require.NoError(t, submitTo(t.Context(), h, 5*time.Minute))
		assert.Equal(t, 3, h.runs)
		assert.Equal(t, time.Minute, time.Since(start), "two polls of 30 seconds")
	})
}

func TestCleanup_ARunCanceledInTheWaitStartsNoOtherCommand(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		h := cleaning(10, model.Cleanup{State: model.CleanupBusy})

		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()

		require.ErrorIs(t, submitTo(ctx, h, time.Hour), context.DeadlineExceeded)
		assert.Equal(t, 2, h.runs)
	})
}

func TestCleanup_ARunCanceledWhileTheCommandRunsEndsAsACancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	h := cleaning(10)
	h.during, h.cleanErr = cancel, context.Canceled

	err := submitTo(ctx, h, 0)
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, host.ErrDiskLow, "the run was canceled, the disk did not refuse it")
	assert.Equal(t, 1, h.runs)
}

func TestStartCleanup_TheWrapperPassesTheStartToAHostThatHasOne(t *testing.T) {
	t.Parallel()

	h := cleaning(10)
	require.NoError(t, host.StartCleanup(t.Context(), host.WithDiskFloor(h, 50)))
	assert.Equal(t, 1, h.starts)

	h.cleanErr = errNoCleanupStart
	require.ErrorIs(t, host.StartCleanup(t.Context(), host.WithDiskFloor(h, 50)), errNoCleanupStart)

	require.NoError(t, host.StartCleanup(t.Context(), host.WithDiskFloor(h.stubHost, 50)), "a provider with no cleanup has nothing to start")
	assert.Equal(t, 2, h.starts)
}

func TestReadCandidates_OnlyAnUpHostUnderItsFloorIsLow(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		change func(*model.HostStatus)
		want   bool
	}{
		"under the floor": {func(*model.HostStatus) {}, true},
		"over the floor":  {func(s *model.HostStatus) { s.Disk.FreeBytes = 60 * gb }, false},
		"unreadable disk": {func(s *model.HostStatus) { s.Disk.Readable = false }, false},
		"draining":        {func(s *model.HostStatus) { s.State = model.HostDraining }, false},
		"absent":          {func(s *model.HostStatus) { s.State = model.HostAbsent }, false},
	} {
		h := cleaning(10)
		tc.change(&h.status)

		assert.Equal(t, tc.want, candidateOf(t, host.WithDiskFloor(h, 50), host.Admission{}).Low, name)
	}
}

func TestReadHosts_AHostUnderItsFloorSaysWhatItsCleanupDoes(t *testing.T) {
	t.Parallel()

	started, ended, exit := readAt.Add(-time.Hour), readAt.Add(-time.Minute), 3

	for name, tc := range map[string]struct {
		run     model.Cleanup
		command bool
		held    []string
		want    host.DiskLow
	}{
		"no command":          {run: model.Cleanup{State: model.CleanupEnded, Started: started}, want: host.DiskLow{FloorGB: 50}},
		"no run yet":          {command: true, want: host.DiskLow{FloorGB: 50, Command: true}},
		"a job runs":          {run: model.Cleanup{State: model.CleanupEnded, Started: started}, command: true, held: []string{model.GateClass}, want: host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupBusy}},
		"the cleanup runs":    {run: model.Cleanup{State: model.CleanupRunning, Started: started}, command: true, held: []string{model.GateClass}, want: host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupRunning, Started: &started}},
		"the cleanup ended":   {run: model.Cleanup{State: model.CleanupEnded, Started: started, Ended: ended, Exit: exit}, command: true, want: host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupEnded, Started: &started, Ended: &ended, Exit: &exit}},
		"a recent run":        {run: model.Cleanup{State: model.CleanupStopped, Recent: true, Started: started}, command: true, want: host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupStopped, Recent: true, Started: &started}},
		"the cleanup stopped": {run: model.Cleanup{State: model.CleanupStopped, Started: started}, command: true, want: host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupStopped, Started: &started}},
		"a run after now":     {run: model.Cleanup{State: model.CleanupStopped, Ahead: true, Started: started}, command: true, want: host.DiskLow{FloorGB: 50, Command: true, Cleanup: model.CleanupStopped, Started: &started, ClockBack: true}},
	} {
		load := reading(0.1, 0, tc.held...)
		load.Disk, load.Cleanup = model.DiskReading{FreeBytes: 10 * gb, Readable: true}, tc.run
		one := declared("h", &fakeReader{status: model.HostStatus{State: model.HostUp}, load: load})
		one.FloorGB, one.Cleanup = 50, tc.command

		got := readOne(t, one)
		assert.Equal(t, host.VerdictDiskLow, got.Verdict, name)
		require.NotNil(t, got.DiskLow, name)
		assert.Equal(t, tc.want, *got.DiskLow, name)

		one.FloorGB = 5
		assert.Nil(t, readOne(t, one).DiskLow, "a host over its floor: %s", name)
	}
}

func TestReadCandidates_AHostThatIsNotReadySaysWhy(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		change func(*model.HostStatus)
		want   string
	}{
		"ready":           {func(s *model.HostStatus) { s.Disk.FreeBytes = 60 * gb }, ""},
		"under the floor": {func(*model.HostStatus) {}, "10 GB free, floor 50 GB: " + host.ErrDiskLow.Error()},
		"unreadable disk": {func(s *model.HostStatus) { s.Disk.Readable = false }, host.ErrDiskRead.Error()},
		"draining":        {func(s *model.HostStatus) { s.State = model.HostDraining }, "the host is draining"},
		"absent":          {func(s *model.HostStatus) { s.State = model.HostAbsent }, "the host is absent"},
	} {
		h := cleaning(10)
		tc.change(&h.status)

		got := candidateOf(t, host.WithDiskFloor(h, 50), host.Admission{})
		assert.Equal(t, tc.want, got.Closed, name)
		assert.Equal(t, tc.want == "", got.Ready, name)
	}
}
