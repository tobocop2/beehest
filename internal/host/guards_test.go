package host_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

var errDown = errors.New("down")

// stubHost answers Status, Wait and Down from fields. Every other method does nothing.
type stubHost struct {
	status    model.HostStatus
	statusErr error
	state     model.JobState
	waitErr   error
	root      string
	rootErr   error
	downs     int
	submits   int
}

func (s *stubHost) WorkRoot(context.Context) (string, error) { return s.root, s.rootErr }

func (*stubHost) Log(context.Context, model.JobID) (string, error) { return "", nil }

func (*stubHost) Up(context.Context) error { return nil }

func (s *stubHost) Status(context.Context) (model.HostStatus, error) { return s.status, s.statusErr }

func (s *stubHost) Down(context.Context) error {
	s.downs++
	s.status.State = model.HostAbsent

	return nil
}

func (s *stubHost) Submit(context.Context, model.JobSpec) (model.JobID, error) {
	s.submits++

	return "1", nil
}

func (s *stubHost) Wait(context.Context, model.JobID) (model.JobState, error) {
	return s.state, s.waitErr
}

func (*stubHost) Cancel(context.Context, model.JobID) error { return nil }

func (*stubHost) LostProof(context.Context, model.JobID) (model.LostProof, error) {
	return model.LostProof{}, nil
}

const gb = 1 << 30

func TestDiskFloor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		host    *stubHost
		wantErr error
	}{
		{"enough_space", &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 60 * gb, Readable: true}}}, nil},
		{"exactly_the_floor", &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 50 * gb, Readable: true}}}, nil},
		{"under_the_floor", &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 49 * gb, Readable: true}}}, host.ErrDiskLow},
		{"unreadable_reading", &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 900 * gb}}}, host.ErrDiskRead},
		{"status_fails", &stubHost{statusErr: errDown}, host.ErrDiskRead},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := host.DiskFloor(t.Context(), tc.host, 50)

			if tc.wantErr == nil {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestDiskFloor_ABrokenStatusKeepsItsCause(t *testing.T) {
	t.Parallel()

	require.ErrorIs(t, host.DiskFloor(t.Context(), &stubHost{statusErr: errDown}, 50), errDown)
}

func TestReady_OnlyAnUpHostWithEnoughSpaceTakesAJob(t *testing.T) {
	t.Parallel()

	roomy := model.DiskReading{FreeBytes: 60 * gb, Readable: true}
	tests := []struct {
		name string
		host *stubHost
		want bool
	}{
		{"up_with_space", &stubHost{status: model.HostStatus{State: model.HostUp, Disk: roomy}}, true},
		{"absent", &stubHost{status: model.HostStatus{State: model.HostAbsent, Disk: roomy}}, false},
		{"draining", &stubHost{status: model.HostStatus{State: model.HostDraining, Disk: roomy}}, false},
		{"under_the_floor", &stubHost{status: model.HostStatus{State: model.HostUp, Disk: model.DiskReading{FreeBytes: 49 * gb, Readable: true}}}, false},
		{"unreadable_disk", &stubHost{status: model.HostStatus{State: model.HostUp, Disk: model.DiskReading{FreeBytes: 900 * gb}}}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wrapped, err := host.Ready(t.Context(), host.WithDiskFloor(tc.host, 50))
			require.NoError(t, err)
			assert.Equal(t, tc.want, wrapped, "a host with the disk floor")

			keeping, err := host.Ready(t.Context(), host.WithDiskWait(&tearing{stubHost: tc.host}, 50, time.Hour, time.Hour, host.NewFleet()))
			require.NoError(t, err)
			assert.Equal(t, tc.want, keeping, "a host with the disk floor and a teardown")
		})
	}
}

func TestReady_AHostWithNoFloorIsReadyWhenItIsUp(t *testing.T) {
	t.Parallel()

	up, err := host.Ready(t.Context(), &stubHost{status: model.HostStatus{State: model.HostUp}})
	require.NoError(t, err)
	assert.True(t, up)

	draining, err := host.Ready(t.Context(), &stubHost{status: model.HostStatus{State: model.HostDraining}})
	require.NoError(t, err)
	assert.False(t, draining)
}

func TestReady_AStatusThatFailsIsAnErrorWithItsCause(t *testing.T) {
	t.Parallel()

	for name, h := range map[string]host.Host{
		"plain":   &stubHost{statusErr: errDown},
		"floored": host.WithDiskFloor(&stubHost{statusErr: errDown}, 50),
	} {
		ready, err := host.Ready(t.Context(), h)
		require.ErrorIs(t, err, errDown, name)
		assert.False(t, ready, name)
	}
}

func TestWithDiskFloor_ASubmitStartsOnlyOnAHostAboveTheFloor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		host       *stubHost
		wantErr    error
		wantSubmit int
	}{
		{"enough_space", &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 60 * gb, Readable: true}}}, nil, 1},
		{"under_the_floor", &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 10 * gb, Readable: true}}}, host.ErrDiskLow, 0},
		{"unreadable_reading", &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 900 * gb}}}, host.ErrDiskRead, 0},
		{"status_fails", &stubHost{statusErr: errDown}, errDown, 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			id, err := host.WithDiskFloor(tc.host, 50).Submit(t.Context(), model.JobSpec{Name: "gate-p"})

			assert.Equal(t, tc.wantSubmit, tc.host.submits)

			if tc.wantErr == nil {
				require.NoError(t, err)
				assert.Equal(t, model.JobID("1"), id)

				return
			}

			require.ErrorIs(t, err, tc.wantErr)
			assert.Empty(t, id)
			assert.Contains(t, err.Error(), "job gate-p does not start")
		})
	}
}

func TestWithDiskFloor_UnderTheFloorNamesTheFreeAndTheNeededSpace(t *testing.T) {
	t.Parallel()

	stub := &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 10 * gb, Readable: true}}}
	_, err := host.WithDiskFloor(stub, 50).Submit(t.Context(), model.JobSpec{Name: "j"})

	require.ErrorContains(t, err, "10 GB free, floor 50 GB")
}

// freeing is a host whose free space grows by 30 GB at each Status call, from a start value.
type freeing struct {
	*stubHost

	free  uint64
	reads int
}

func (f *freeing) Status(context.Context) (model.HostStatus, error) {
	f.reads++
	f.free += 30 * gb

	return model.HostStatus{State: model.HostUp, Disk: model.DiskReading{FreeBytes: f.free, Readable: true}}, nil
}

func TestWithDiskWait_AJobWaitsForTheSpaceInsteadOfRefusing(t *testing.T) {
	t.Parallel()

	stub := &freeing{stubHost: &stubHost{}, free: 0}
	id, err := host.WithDiskWait(stub, 50, time.Minute, time.Millisecond, host.NewFleet()).Submit(t.Context(), model.JobSpec{Name: "gate-p"})

	require.NoError(t, err)
	assert.Equal(t, model.JobID("1"), id)
	assert.Equal(t, 2, stub.reads, "one read under the floor, one above it")
	assert.Equal(t, 1, stub.submits)
}

func TestWithDiskWait_AJobStillUnderTheFloorWhenTheWaitEndsIsRefused(t *testing.T) {
	t.Parallel()

	stub := &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 10 * gb, Readable: true}}}
	_, err := host.WithDiskWait(stub, 50, 20*time.Millisecond, time.Millisecond, host.NewFleet()).Submit(t.Context(), model.JobSpec{Name: "gate-p"})

	require.ErrorIs(t, err, host.ErrDiskLow)
	require.ErrorContains(t, err, "10 GB free, floor 50 GB")
	assert.Zero(t, stub.submits)
}

func TestWithDiskWait_AnUnreadableDiskIsRefusedAtOnceWithoutWaiting(t *testing.T) {
	t.Parallel()

	stub := &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 900 * gb}}}
	started := time.Now()
	_, err := host.WithDiskWait(stub, 50, time.Hour, time.Hour, host.NewFleet()).Submit(t.Context(), model.JobSpec{Name: "gate-p"})

	require.ErrorIs(t, err, host.ErrDiskRead)
	assert.Less(t, time.Since(started), time.Minute)
	assert.Zero(t, stub.submits)
}

func TestWithDiskWait_ACanceledContextEndsTheWait(t *testing.T) {
	t.Parallel()

	stub := &stubHost{status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 10 * gb, Readable: true}}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := host.WithDiskWait(stub, 50, time.Hour, time.Hour, host.NewFleet()).Submit(ctx, model.JobSpec{Name: "gate-p"})

	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, stub.submits)
}

func TestWithDiskFloor_EveryOtherMethodIsTheMethodOfTheHost(t *testing.T) {
	t.Parallel()

	stub := &stubHost{state: model.JobSucceeded}
	wrapped := host.WithDiskFloor(stub, 50)

	state, err := wrapped.Wait(t.Context(), "1")
	require.NoError(t, err)
	assert.Equal(t, model.JobSucceeded, state)
	assert.Zero(t, stub.submits)
}

// tearing is a stubHost with a Teardown, as the providers have.
type tearing struct {
	*stubHost

	teardowns int
}

func (h *tearing) Teardown(context.Context) error {
	h.teardowns++

	return nil
}

func TestDiskGuards_KeepTheTeardownOfAHostThatHasOne(t *testing.T) {
	t.Parallel()

	type keeper interface {
		Teardown(ctx context.Context) error
	}

	for name, wrap := range map[string]func(host.Host) host.Host{
		"floor": func(h host.Host) host.Host { return host.WithDiskFloor(h, 50) },
		"wait":  func(h host.Host) host.Host { return host.WithDiskWait(h, 50, time.Hour, time.Hour, host.NewFleet()) },
	} {
		inner := &tearing{stubHost: &stubHost{}}
		wrapped, ok := wrap(inner).(keeper)

		require.True(t, ok, "%s: a wrapped provider keeps its Teardown, or host_teardown cannot bank its work", name)
		require.NoError(t, wrapped.Teardown(t.Context()), name)
		assert.Equal(t, 1, inner.teardowns, name)

		_, ok = wrap(&stubHost{}).(keeper)
		assert.False(t, ok, "%s: a host with no Teardown gets none, so a caller still sees it cannot bank", name)
	}
}

func TestHost_AProviderWithNoDrainAndNoResumeMeetsTheContract(t *testing.T) {
	t.Parallel()

	// stubHost has the nine methods of the contract and no Drain or Resume.
	var h host.Host = &stubHost{root: "/work", status: model.HostStatus{Disk: model.DiskReading{FreeBytes: 60 * gb, Readable: true}}}

	id, err := host.WithDiskFloor(h, 50).Submit(t.Context(), model.JobSpec{Name: "gate-p"})
	require.NoError(t, err, "the disk floor wraps a host with no drain")
	assert.Equal(t, model.JobID("1"), id)

	find := &proctest.Scripted{}
	find.Plan("/work/a/.git\x00", "/work")

	require.NoError(t, host.Teardown(t.Context(), h, emptyRepo(), find, privateURL), "Teardown stops a host with no drain")
}

func TestWaitJob(t *testing.T) {
	t.Parallel()

	for _, state := range []model.JobState{model.JobSucceeded, model.JobFailed, model.JobCanceled} {
		got, err := host.WaitJob(t.Context(), &stubHost{state: state}, "7")

		require.NoError(t, err)
		assert.Equal(t, state, got)
	}
}

func TestWaitJob_RefusesAStateThatIsNotFinal(t *testing.T) {
	t.Parallel()

	for _, state := range []model.JobState{model.JobRunning, model.JobPending, model.JobUnknown, ""} {
		got, err := host.WaitJob(t.Context(), &stubHost{state: state}, "7")

		require.ErrorIs(t, err, host.ErrJobState, string(state))
		assert.Equal(t, model.JobUnknown, got)
	}
}

func TestWaitJob_ReturnsTheErrorOfTheWait(t *testing.T) {
	t.Parallel()

	got, err := host.WaitJob(t.Context(), &stubHost{state: model.JobSucceeded, waitErr: errDown}, "7")

	require.ErrorIs(t, err, errDown)
	assert.Equal(t, model.JobSucceeded, got, "the state comes back with the error")
}

// emptyRepo answers git for a repository with no branch, tag, stash entry or worktree commit.
func emptyRepo() *proctest.Scripted {
	git := &proctest.Scripted{}
	git.Plan("", "for-each-ref")
	git.Plan("", "worktree", "list")
	git.PlanResult(model.CommandResult{ExitCode: 1}, "config", "--get-regexp")

	return git
}

func TestTeardown_StopsAHostWithNoUnbankedWork(t *testing.T) {
	t.Parallel()

	find := &proctest.Scripted{}
	find.Plan("/work/a/.git\x00", "/work")
	h := &stubHost{root: "/work"}

	require.NoError(t, host.Teardown(t.Context(), h, emptyRepo(), find, privateURL))
	assert.Equal(t, 1, h.downs)
}

func TestTeardown_ScansTheWorkRootOfTheHost(t *testing.T) {
	t.Parallel()

	find := &proctest.Scripted{}
	find.Plan("/srv/lane/a/.git\x00", "/srv/lane")
	h := &stubHost{root: "/srv/lane"}

	require.NoError(t, host.Teardown(t.Context(), h, emptyRepo(), find, privateURL))
	assert.True(t, find.Called("-H", "/srv/lane"), "the scan starts at the root the host names")
}

func TestTeardown_KeepsTheHostUpWhenItsWorkRootIsUnknown(t *testing.T) {
	t.Parallel()

	h := &stubHost{rootErr: errDown}

	err := host.Teardown(t.Context(), h, emptyRepo(), &proctest.Scripted{}, privateURL)

	require.ErrorIs(t, err, errDown)
	require.ErrorContains(t, err, "host stays up")
	assert.Zero(t, h.downs)
}

func TestTeardown_KeepsTheHostUpWhenTheGuardsRefuse(t *testing.T) {
	t.Parallel()

	noRepos := &proctest.Scripted{}
	noRepos.Plan("\x00", "/work")

	unbanked := &proctest.Scripted{}
	unbanked.Plan("/work/a/.git\x00", "/work")

	tests := map[string]struct {
		git, find *proctest.Scripted
		want      error
	}{
		"no_repository":  {emptyRepo(), noRepos, host.ErrNoRepos},
		"unbanked_work":  {scriptedRepo(), unbanked, host.ErrUnbanked},
		"scan_cannot_go": {emptyRepo(), proctest.Always(model.CommandResult{ExitCode: 1, Stderr: "denied"}), nil},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := &stubHost{root: "/work"}
			err := host.Teardown(t.Context(), h, tc.git, tc.find, "")

			require.ErrorContains(t, err, "host stays up")

			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}

			assert.Zero(t, h.downs, "work that is not banked keeps the host up")
		})
	}
}

func TestTeardown_ReturnsTheErrorOfDown(t *testing.T) {
	t.Parallel()

	find := &proctest.Scripted{}
	find.Plan("/work/a/.git\x00", "/work")

	err := host.Teardown(t.Context(), downFails{&stubHost{root: "/work"}}, emptyRepo(), find, privateURL)

	require.ErrorIs(t, err, errDown)
}

// downKeeps is a host whose Down returns no error and does nothing, as a provider whose delete call is lost does.
type downKeeps struct{ *stubHost }

func (d downKeeps) Down(context.Context) error {
	d.downs++

	return nil
}

func TestTeardown_AuditsThatTheHostIsGoneAfterDown(t *testing.T) {
	t.Parallel()

	find := &proctest.Scripted{}
	find.Plan("/work/a/.git\x00", "/work")

	kept := &stubHost{root: "/work", status: model.HostStatus{State: model.HostUp}}
	err := host.Teardown(t.Context(), downKeeps{kept}, emptyRepo(), find, privateURL)

	require.ErrorIs(t, err, host.ErrNotDeleted)
	require.ErrorContains(t, err, "up")
}

func TestTeardown_AHostThatCannotBeReadAfterDownIsNotConfirmedDeleted(t *testing.T) {
	t.Parallel()

	find := &proctest.Scripted{}
	find.Plan("/work/a/.git\x00", "/work")

	err := host.Teardown(t.Context(), downKeeps{&stubHost{root: "/work", statusErr: errDown}}, emptyRepo(), find, privateURL)

	require.ErrorIs(t, err, host.ErrNotDeleted)
	require.ErrorIs(t, err, errDown)
}

// downFails is a host whose Down fails. Every other method does nothing.
type downFails struct{ *stubHost }

func (downFails) Down(context.Context) error { return errDown }

// givenStub is a stub host whose machine the owner provides.
type givenStub struct{ *stubHost }

func (givenStub) MachineGiven() bool { return true }

// machineGiven asks a host whether the owner provides its machine, as the caller of the contract does.
func machineGiven(h host.Host) bool {
	given, ok := h.(interface{ MachineGiven() bool })

	return ok && given.MachineGiven()
}

func TestMachineGiven_AWrappedHostKeepsTheAnswerOfItsProvider(t *testing.T) {
	t.Parallel()

	fleet := host.NewFleet()

	assert.True(t, machineGiven(host.WithDiskFloor(givenStub{&stubHost{}}, 50)), "a provider that gives its machine")
	assert.True(t, machineGiven(host.WithDiskWait(givenStub{&stubHost{}}, 50, time.Hour, time.Hour, fleet)), "with a wait")
	assert.False(t, machineGiven(host.WithDiskFloor(&stubHost{}, 50)), "a provider that says nothing starts its machine")
	assert.False(t, machineGiven(host.WithDiskWait(&tearing{stubHost: &stubHost{}}, 50, time.Hour, time.Hour, fleet)), "a provider with a teardown that says nothing")
}

// sizedProvider is a stub host with a size table. It records the queue length of each sized start.
type sizedProvider struct {
	*stubHost

	queued []int
}

func (*sizedProvider) HasSizeTable() bool { return true }

func (p *sizedProvider) UpQueued(_ context.Context, queued int) error {
	p.queued = append(p.queued, queued)

	return nil
}

// upCounter is a stub host that counts its plain starts.
type upCounter struct {
	*stubHost

	ups int
}

func (u *upCounter) Up(context.Context) error {
	u.ups++

	return nil
}

// hasSizeTable asks a host whether it has a size table, as the caller of the contract does.
func hasSizeTable(h host.Host) bool {
	sized, ok := h.(interface{ HasSizeTable() bool })

	return ok && sized.HasSizeTable()
}

func TestHasSizeTable_AWrappedHostKeepsTheAnswerOfItsProvider(t *testing.T) {
	t.Parallel()

	fleet := host.NewFleet()

	assert.True(t, hasSizeTable(host.WithDiskFloor(&sizedProvider{stubHost: &stubHost{}}, 50)), "a provider with a size table")
	assert.True(t, hasSizeTable(host.WithDiskWait(&sizedProvider{stubHost: &stubHost{}}, 50, time.Hour, time.Hour, fleet)), "with a wait")
	assert.False(t, hasSizeTable(host.WithDiskFloor(&stubHost{}, 50)), "a provider that says nothing has no size table")
	assert.False(t, hasSizeTable(host.WithDiskWait(&tearing{stubHost: &stubHost{}}, 50, time.Hour, time.Hour, fleet)), "a provider with a teardown that says nothing")
}

func TestUpQueued_AWrappedHostStartsItsProviderAtTheSizeOfTheQueue(t *testing.T) {
	t.Parallel()

	provider := &sizedProvider{stubHost: &stubHost{}}
	wrapped := host.WithDiskWait(provider, 50, time.Hour, time.Hour, host.NewFleet())

	sized, ok := wrapped.(interface {
		UpQueued(ctx context.Context, queued int) error
	})
	require.True(t, ok, "the wrapped host offers the sized start")
	require.NoError(t, sized.UpQueued(t.Context(), 7))

	assert.Equal(t, []int{7}, provider.queued)
}

func TestUpQueued_AWrappedHostWithNoSizeTableStartsAsUpDoes(t *testing.T) {
	t.Parallel()

	provider := &upCounter{stubHost: &stubHost{}}
	wrapped := host.WithDiskFloor(provider, 50)

	sized, ok := wrapped.(interface {
		UpQueued(ctx context.Context, queued int) error
	})
	require.True(t, ok, "the wrapped host offers the sized start")
	require.NoError(t, sized.UpQueued(t.Context(), 7))

	assert.Equal(t, 1, provider.ups)
}

// tableOnly is a stub host that has a size table and no sized start.
type tableOnly struct{ *stubHost }

func (tableOnly) HasSizeTable() bool { return true }

// queueOnly is a stub host that has a sized start and no size table answer. It records the queue length.
type queueOnly struct {
	*stubHost

	queued []int
}

func (q *queueOnly) UpQueued(_ context.Context, queued int) error {
	q.queued = append(q.queued, queued)

	return nil
}

func TestHasSizeTable_AProviderWithOnlyTheAnswerIsKeptWithoutASizedStart(t *testing.T) {
	t.Parallel()

	assert.True(t, hasSizeTable(host.WithDiskFloor(tableOnly{&stubHost{}}, 50)))
}

func TestUpQueued_AProviderWithOnlyTheSizedStartIsKeptWithoutASizeTableAnswer(t *testing.T) {
	t.Parallel()

	provider := &queueOnly{stubHost: &stubHost{}}
	wrapped := host.WithDiskFloor(provider, 50)

	sized, ok := wrapped.(interface {
		UpQueued(ctx context.Context, queued int) error
	})
	require.True(t, ok)
	require.NoError(t, sized.UpQueued(t.Context(), 4))

	assert.False(t, hasSizeTable(wrapped), "no answer from the provider gives false")
	assert.Equal(t, []int{4}, provider.queued)
}

// tablelessSized is a stub host with a sized start whose size table answer is false.
type tablelessSized struct{ *sizedProvider }

func (tablelessSized) HasSizeTable() bool { return false }

func TestHasSizeTable_AWrappedHostKeepsAFalseAnswerOfAProviderWithASizedStart(t *testing.T) {
	t.Parallel()

	assert.False(t, hasSizeTable(host.WithDiskFloor(tablelessSized{&sizedProvider{stubHost: &stubHost{}}}, 50)))
}

// lstHost is a host whose provider keeps a listing of what it holds. Down returns downErr and keeps the listing as it is.
type lstHost struct {
	*stubHost

	downErr  error
	remnants []model.Remnant
	listErr  error
	lists    int
}

func (l *lstHost) Down(context.Context) error {
	l.downs++

	return l.downErr
}

func (l *lstHost) Remaining(context.Context) ([]model.Remnant, error) {
	l.lists++

	return l.remnants, l.listErr
}

var (
	lstInstance = model.Remnant{Kind: model.RemnantInstance, Name: "node-1", State: "UP"}
	lstDisk     = model.Remnant{Kind: model.RemnantDisk, Name: "disk-1", State: "READY"}
)

func lstTeardown(t *testing.T, h host.Host) error {
	t.Helper()

	find := &proctest.Scripted{}
	find.Plan("/work/a/.git\x00", "/work")

	return host.Teardown(t.Context(), h, emptyRepo(), find, privateURL)
}

func TestTeardown_ReadsTheListingAfterARejectedDown(t *testing.T) {
	t.Parallel()

	l := &lstHost{stubHost: &stubHost{root: "/work"}, downErr: errDown, remnants: []model.Remnant{lstInstance}}
	err := lstTeardown(t, l)

	require.ErrorIs(t, err, host.ErrNotDeleted)
	require.ErrorIs(t, err, errDown)
	require.ErrorContains(t, err, "node-1")
	assert.Equal(t, 1, l.lists)
}

func TestTeardown_ReadsTheListingAfterATimedOutDown(t *testing.T) {
	t.Parallel()

	l := &lstHost{stubHost: &stubHost{root: "/work"}, downErr: context.DeadlineExceeded, remnants: []model.Remnant{lstDisk}}
	err := lstTeardown(t, l)

	require.ErrorIs(t, err, host.ErrNotDeleted)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, 1, l.lists)
}

func TestTeardown_ADiskThatStaysAfterDownIsNotConfirmedDeleted(t *testing.T) {
	t.Parallel()

	l := &lstHost{stubHost: &stubHost{root: "/work"}, remnants: []model.Remnant{lstDisk}}
	err := lstTeardown(t, l)

	require.ErrorIs(t, err, host.ErrNotDeleted)
	require.ErrorContains(t, err, "disk disk-1 (READY)")
}

func TestTeardown_ARejectedDownThatLeftNothingSucceeds(t *testing.T) {
	t.Parallel()

	l := &lstHost{stubHost: &stubHost{root: "/work"}, downErr: errDown}

	require.NoError(t, lstTeardown(t, l))
}

func TestTeardown_AnUnreadableListingIsNotConfirmedDeleted(t *testing.T) {
	t.Parallel()

	errList := errors.New("listing refused")
	l := &lstHost{stubHost: &stubHost{root: "/work"}, listErr: errList}
	err := lstTeardown(t, l)

	require.ErrorIs(t, err, host.ErrNotDeleted)
	require.ErrorIs(t, err, errList)
}

func TestTeardown_NamesEachRemnantAndKeepsTheDownError(t *testing.T) {
	t.Parallel()

	l := &lstHost{stubHost: &stubHost{root: "/work"}, downErr: errDown, remnants: []model.Remnant{lstInstance, lstDisk}}
	err := lstTeardown(t, l)

	require.ErrorContains(t, err, "instance node-1 (UP)")
	require.ErrorContains(t, err, "disk disk-1 (READY)")
	require.ErrorIs(t, err, errDown)
}

func TestTeardown_ReadsTheListingOnceAndDeletesOnce(t *testing.T) {
	t.Parallel()

	l := &lstHost{stubHost: &stubHost{root: "/work"}, remnants: []model.Remnant{lstInstance}}
	require.Error(t, lstTeardown(t, l))

	assert.Equal(t, 1, l.downs)
	assert.Equal(t, 1, l.lists)
}

func TestTeardown_StatusOnlyProviderUsesStatusAsTheListing(t *testing.T) {
	t.Parallel()

	kept := &stubHost{root: "/work", status: model.HostStatus{State: model.HostUp}}
	err := lstTeardown(t, downKeeps{kept})

	require.ErrorIs(t, err, host.ErrNotDeleted)
	require.ErrorContains(t, err, "instance host (up)")
}

func TestTeardown_ACanceledRunReadsNothing(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	l := &lstHost{stubHost: &stubHost{root: "/work"}, downErr: errDown}

	find := &proctest.Scripted{}
	find.Plan("/work/a/.git\x00", "/work")

	canceling := cancelOnDown{lstHost: l, cancel: cancel}
	err := host.Teardown(ctx, canceling, emptyRepo(), find, privateURL)

	require.ErrorIs(t, err, host.ErrNotDeleted)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, errDown)
	assert.Zero(t, l.lists)
}

// cancelOnDown is a host whose Down cancels the run, as the end of a run does.
type cancelOnDown struct {
	*lstHost

	cancel context.CancelFunc
}

func (c cancelOnDown) Down(ctx context.Context) error {
	c.cancel()

	return c.lstHost.Down(ctx)
}

func TestAuditFailedUp_ReportsWhatAFailedStartLeft(t *testing.T) {
	t.Parallel()

	l := &lstHost{stubHost: &stubHost{}, remnants: []model.Remnant{lstDisk}}
	err := host.AuditFailedUp(t.Context(), l, errDown)

	require.ErrorIs(t, err, host.ErrLeftBehind)
	require.ErrorIs(t, err, errDown)
	require.ErrorContains(t, err, "disk-1")
	assert.Equal(t, 1, l.lists)
}

func TestAuditFailedUp_AnUnreadableListingAfterAFailedStartIsLeftBehind(t *testing.T) {
	t.Parallel()

	errList := errors.New("listing refused")
	l := &lstHost{stubHost: &stubHost{}, listErr: errList}
	err := host.AuditFailedUp(t.Context(), l, errDown)

	require.ErrorIs(t, err, host.ErrLeftBehind)
	require.ErrorIs(t, err, errList)
	require.ErrorIs(t, err, errDown)
}

func TestAuditFailedUp_ASilentStartIsNotCreated(t *testing.T) {
	t.Parallel()

	err := host.AuditFailedUp(t.Context(), &lstHost{stubHost: &stubHost{}}, nil)

	require.ErrorIs(t, err, host.ErrNotCreated)
}

func TestAuditFailedUp_AStartThatCreatedTheHostIsNoError(t *testing.T) {
	t.Parallel()

	require.NoError(t, host.AuditFailedUp(t.Context(), &lstHost{stubHost: &stubHost{}, remnants: []model.Remnant{lstInstance}}, nil))
}

func TestAuditFailedUp_AnUnreadableListingAfterAStartThatReturnedIsNoError(t *testing.T) {
	t.Parallel()

	require.NoError(t, host.AuditFailedUp(t.Context(), &lstHost{stubHost: &stubHost{}, listErr: errDown}, nil))
}

func TestAuditFailedUp_NoSurvivorKeepsTheStartError(t *testing.T) {
	t.Parallel()

	err := host.AuditFailedUp(t.Context(), &lstHost{stubHost: &stubHost{}}, errDown)

	require.Equal(t, errDown, err)
}

func TestAuditFailedUp_ACanceledRunReadsNothing(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	l := &lstHost{stubHost: &stubHost{}, remnants: []model.Remnant{lstDisk}}

	require.Equal(t, errDown, host.AuditFailedUp(ctx, l, errDown))
	assert.Zero(t, l.lists)
}

func TestAuditFailedUp_ANonOwningHostIsNeverRead(t *testing.T) {
	t.Parallel()

	l := &lstHost{stubHost: &stubHost{}}

	require.Equal(t, errDown, host.AuditFailedUp(t.Context(), lstGiven{l}, errDown))
	require.NoError(t, host.AuditFailedUp(t.Context(), lstGiven{l}, nil))
	assert.Zero(t, l.lists)
}

// lstGiven is a listing host whose machine the owner provides.
type lstGiven struct{ *lstHost }

func (lstGiven) MachineGiven() bool { return true }

func TestFloored_ForwardsTheListing(t *testing.T) {
	t.Parallel()

	l := &lstHost{stubHost: &stubHost{}, remnants: []model.Remnant{lstDisk}}
	got, err := host.Remaining(t.Context(), host.WithDiskFloor(l, 1))

	require.NoError(t, err)
	assert.Equal(t, []model.Remnant{lstDisk}, got)
	assert.Equal(t, 1, l.lists)
}

func TestFloored_ReadsAProviderWithNoListingThroughStatus(t *testing.T) {
	t.Parallel()

	up := &stubHost{status: model.HostStatus{State: model.HostUp}}
	got, err := host.Remaining(t.Context(), host.WithDiskFloor(up, 1))

	require.NoError(t, err)
	assert.Equal(t, []model.Remnant{{Kind: model.RemnantInstance, Name: "host", State: "up"}}, got)

	gone, err := host.Remaining(t.Context(), host.WithDiskFloor(&stubHost{status: model.HostStatus{State: model.HostAbsent}}, 1))
	require.NoError(t, err)
	assert.Empty(t, gone)

	_, err = host.Remaining(t.Context(), host.WithDiskFloor(&stubHost{statusErr: errDown}, 1))
	require.ErrorIs(t, err, errDown)
}
