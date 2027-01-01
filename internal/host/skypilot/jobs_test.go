package skypilot

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

var errHang = errors.New("the wait did not end")

// stepClock is a clock that a pause moves. A wait that needs more than five hundred pauses is a hang.
type stepClock struct {
	now   time.Time
	steps int
}

func (c *stepClock) clock() jobwait.Clock {
	return jobwait.Clock{
		Poll: 10 * time.Second,
		Now:  func() time.Time { return c.now },
		Sleep: func(_ context.Context, d time.Duration) error {
			if c.steps++; c.steps > 500 {
				return errHang
			}

			c.now = c.now.Add(d)

			return nil
		},
	}
}

// refuseCancelWithoutYes is the sky CLI with no terminal: `sky cancel` asks for a confirmation and aborts, unless the flag -y is given.
func refuseCancelWithoutYes(args []string) (string, bool) {
	if args[0] == "cancel" && !slices.Contains(args, "-y") {
		return "Aborted!", false
	}

	return "", true
}

// newJobHost returns a host over scripted runners. The sky lists the cluster as up with the launch hash h1, the marker of Drain is absent,
// and the wait runs on a clock that a pause moves. The nonce of every job is n1.
func newJobHost(t *testing.T) (*Host, *proctest.Scripted, *proctest.Scripted) {
	t.Helper()

	sky, ssh := (&proctest.Scripted{}).Strict(refuseCancelWithoutYes), &proctest.Scripted{}
	clock := &stepClock{now: time.Unix(1_000_000, 0)}

	h, err := New(clusterName, hostConfig(nil), sky, ssh, WithClock(clock.clock()), WithNonce(func() string { return "n1" }))
	require.NoError(t, err)

	sky.Plan(upList, "status")
	ssh.PlanResult(model.CommandResult{ExitCode: 1}, "sh", ".beehest/draining")

	return h, sky, ssh
}

// queuedJob is the answer of `sky queue -o json` with one job.
func queuedJob(number int, name, status string) string {
	return `{"lane-host": [{"job_id": ` + strconv.Itoa(number) + `, "job_name": "` + name + `", "status": "` + status + `", "log_path": "~/sky_logs/job"}]}`
}

func TestSubmit_RunsOneSkyJobNamedByTheNonceUnderTheRunLimit(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.Plan("Job submitted, ID: 3\n", "exec")
	sky.Plan(queuedJob(3, "gate-n1", "RUNNING"), "queue")

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "echo hi"})

	require.NoError(t, err)
	assert.Equal(t, model.JobID("h1:3-n1"), id, "the id holds the launch hash of the cluster, the job number and the nonce")
	assert.Equal(t, []string{"status", "exec", "queue", "status"}, firstWords(sky))
	assert.Equal(t, []string{"exec", clusterName, "-d", "-n", "gate-n1", "--", "cd ~ && timeout -k 30 43200 sh -c 'echo hi'"}, sky.Calls[1],
		"one sky exec, named with the nonce, under a timeout of host.max_run")
}

func TestSubmit_TheIdHoldsTheFolderOfTheJob(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.Plan("", "exec")
	sky.Plan(queuedJob(3, "gate-n1", "RUNNING"), "queue")

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true", Folder: "/home/lane/clone"})

	require.NoError(t, err)

	job, err := parseJobID(id)
	require.NoError(t, err)
	assert.Equal(t, "/home/lane/clone", job.Folder)
}

func TestSubmit_ANameWithAnyCharacterThatSkyRefusesGetsADash(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.Plan("", "exec")
	sky.Plan(queuedJob(3, "beehest-a-b-c-n1", "RUNNING"), "queue")

	_, err := h.Submit(t.Context(), model.JobSpec{Name: "beehest-a/b c", Command: "true"})

	require.NoError(t, err)
	assert.True(t, sky.Called("-n", "beehest-a-b-c-n1"))
}

func TestSubmit_AJobWithASlotWaitsForItInTheScriptOfTheSkyJob(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.Plan("", "exec")
	sky.Plan(queuedJob(3, "gate-n1", "RUNNING"), "queue")

	_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "make check", Slot: model.Slot{Class: "mutation", Count: 2}})

	require.NoError(t, err)

	command := sky.Calls[1][len(sky.Calls[1])-1]
	assert.Contains(t, command, "bh_lock 9", "the script takes a lock file of the class before the command runs")
	assert.Contains(t, command, ".beehest/slots/mutation", "the lock files are in the folder of the class")
	assert.Contains(t, command, ".beehest/waiting-n1", "the marker that the wait reads is named with the nonce")
	assert.Contains(t, command, "make check")
}

func TestSubmit_RefusesAJobThatCannotBeRunBeforeAnySkyCall(t *testing.T) {
	t.Parallel()

	for name, spec := range map[string]model.JobSpec{
		"no name":    {Command: "true"},
		"no command": {Name: "gate"},
		"a slot with a class that is no plain name": {Name: "gate", Command: "true", Slot: model.Slot{Class: "a b", Count: 1}},
		"a folder that is not an absolute path":     {Name: "gate", Command: "true", Folder: "clone"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, ssh := newJobHost(t)

			_, err := h.Submit(t.Context(), spec)

			require.Error(t, err)
			assert.Empty(t, sky.Calls)
			assert.Empty(t, ssh.Calls)
		})
	}
}

func TestSubmit_StartsNothingOnAClusterThatCannotTakeAJob(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		plan func(sky, ssh *proctest.Scripted)
		want error
	}{
		"sky lists no cluster of that name": {func(sky, _ *proctest.Scripted) {
			sky.Plan(`[{"name": "other", "status": "UP", "cluster_hash": "h9"}]`, "status")
		}, errNoCluster},
		"sky lists no launch hash": {func(sky, _ *proctest.Scripted) { sky.Plan(`[{"name": "lane-host", "status": "UP"}]`, "status") }, errClusterHash},
		"sky status fails":         {func(sky, _ *proctest.Scripted) { sky.PlanFail("boom", "status") }, link.ErrCommand},
		"sky status is no list":    {func(sky, _ *proctest.Scripted) { sky.Plan("null", "status") }, errClusterList},
		"the host drains":          {func(_, ssh *proctest.Scripted) { ssh.Plan("", "sh", ".beehest/draining") }, errDraining},
		"the marker read fails": {func(_, ssh *proctest.Scripted) {
			ssh.PlanResult(model.CommandResult{ExitCode: 2}, "sh", ".beehest/draining")
		}, link.ErrCommand},
		"the marker read drops": {func(_, ssh *proctest.Scripted) {
			ssh.PlanResult(model.CommandResult{ExitCode: 255}, "sh", ".beehest/draining")
		}, link.ErrDropped},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, ssh := newJobHost(t)
			tc.plan(sky, ssh)

			_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true"})

			require.ErrorIs(t, err, tc.want)
			assert.False(t, sky.Called("exec"), "no job starts")
		})
	}
}

func TestSubmit_ReportsAFailureOfSkyExecAndOfTheQueueAfterIt(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		plan func(sky *proctest.Scripted)
		want error
	}{
		"sky exec fails":                     {func(sky *proctest.Scripted) { sky.PlanFail("boom", "exec") }, link.ErrCommand},
		"the queue cannot be read":           {func(sky *proctest.Scripted) { sky.Plan("", "exec"); sky.PlanFail("boom", "queue") }, link.ErrCommand},
		"the queue lists no job of the name": {func(sky *proctest.Scripted) { sky.Plan("", "exec"); sky.Plan(queueEmpty, "queue") }, errNotQueued},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, _ := newJobHost(t)
			tc.plan(sky)

			_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true"})

			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestSubmit_AKeyedSubmitStartsNothingWhenTheQueueCannotBeRead(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.PlanFail("boom", "queue")

	_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true", Key: "run-1/step-3"})

	require.ErrorIs(t, err, link.ErrCommand)
	assert.False(t, sky.Called("exec"), "a read that fails is no proof that the job is absent")
}

func TestSubmit_AKeyedSubmitStartsNothingWhenTheQueueHoldsTheNameWithAStatusItCannotRead(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.Plan(queuedJob(4, "gate-"+jobwait.KeyDigest("run-1/step-3"), "WEIRD"), "queue")

	_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true", Key: "run-1/step-3"})

	require.ErrorIs(t, err, errQueueState)
	assert.False(t, sky.Called("exec"), "a job that cannot be read may be the job of the key")
}

func TestSubmit_AKeyedSubmitNamesTheJobByTheDigestOfItsKey(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	name := "gate-" + jobwait.KeyDigest("run-1/step-3")
	sky.Plan(queuedJob(4, name, "RUNNING"), "queue")

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true", Key: "run-1/step-3"})

	require.NoError(t, err)
	assert.Equal(t, model.JobID("h1:4-"+jobwait.KeyDigest("run-1/step-3")), id, "the nonce of a keyed job is the digest of the key")
	assert.False(t, sky.Called("exec"), "the queue holds the job of the key, so none starts")
}

func TestSubmit_AKeyedSubmitTwiceStartsOneJobAndAnotherKeyStartsAnother(t *testing.T) {
	t.Parallel()

	h, c := newFakeHost(t, hosttest.Working)
	require.NoError(t, h.Up(t.Context()))

	spec := model.JobSpec{Name: "gate", Command: "sleep 5", Key: "run-1/step-3"}

	first, err := h.Submit(t.Context(), spec)
	require.NoError(t, err)

	again, err := h.Submit(t.Context(), spec)
	require.NoError(t, err)
	assert.Equal(t, first, again, "the same key gives the same job")
	assert.Equal(t, 1, c.skyCalled("exec"))

	spec.Key = "run-1/step-4"
	other, err := h.Submit(t.Context(), spec)
	require.NoError(t, err)
	assert.NotEqual(t, first, other)
	assert.Equal(t, 2, c.skyCalled("exec"))
}

func TestSubmit_AKeyedSubmitAfterACancelOfItsJobStartsANewJob(t *testing.T) {
	t.Parallel()

	h, c := newFakeHost(t, hosttest.Working)
	require.NoError(t, h.Up(t.Context()))

	spec := model.JobSpec{Name: "gate", Command: "sleep 300", Key: "run-1/step-3"}

	first, err := h.Submit(t.Context(), spec)
	require.NoError(t, err)
	require.NoError(t, h.Cancel(t.Context(), first))
	require.Equal(t, jobCancelStatus, c.jobStatus(1))

	retry, err := h.Submit(t.Context(), spec)
	require.NoError(t, err)
	assert.NotEqual(t, first, retry, "a job that was canceled is not the job of the key")
	assert.Equal(t, 2, c.skyCalled("exec"))
}

func TestSubmit_ARunLimitWithAPartOfASecondGivesTheSkyJobTheNextWholeSecond(t *testing.T) {
	t.Parallel()

	sky, ssh := &proctest.Scripted{}, &proctest.Scripted{}
	config := hostConfig(nil)
	config.MaxRun = 1900 * time.Millisecond

	h, err := New(clusterName, config, sky, ssh, WithNonce(func() string { return "n1" }))
	require.NoError(t, err)

	sky.Plan(upList, "status")
	sky.Plan("", "exec")
	sky.Plan(queuedJob(3, "gate-n1", "RUNNING"), "queue")
	ssh.PlanResult(model.CommandResult{ExitCode: 1}, "sh", ".beehest/draining")

	_, err = h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true"})

	require.NoError(t, err)
	assert.Contains(t, sky.Calls[1][len(sky.Calls[1])-1], "timeout -k 30 2 sh -c")
}

func TestWait_ReadsTheFinalStatusOfTheJobFromTheSkyQueue(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		command string
		want    model.JobState
	}{
		"a command that passes": {hosttest.PassingCommand, model.JobSucceeded},
		"a command that fails":  {hosttest.FailingCommand, model.JobFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, c := newFakeHost(t, hosttest.Working)
			require.NoError(t, h.Up(t.Context()))

			id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: tc.command})
			require.NoError(t, err)

			state, err := h.Wait(t.Context(), id)

			require.NoError(t, err)
			assert.Equal(t, tc.want, state)
			assert.Equal(t, 1, c.skyCalled("exec"), "the job is the one sky job")
		})
	}
}

func TestWait_AStatusThatSkyQueueGivesAndBeehestDoesNotKnowEndsTheWaitWithAnError(t *testing.T) {
	t.Parallel()

	h, c := newFakeHost(t, hosttest.Working)
	require.NoError(t, h.Up(t.Context()))

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: hosttest.UnknownCommand})
	require.NoError(t, err)

	state, err := h.Wait(t.Context(), id)

	require.ErrorIs(t, err, errQueueState)
	assert.False(t, state.Terminal())
	assert.Equal(t, 0, c.skyCalled("cancel"))
}

func TestCancel_StopsTheSkyJobAndTheWaitReadsCanceled(t *testing.T) {
	t.Parallel()

	h, c := newFakeHost(t, hosttest.Working)
	require.NoError(t, h.Up(t.Context()))

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "sleep 300"})
	require.NoError(t, err)

	require.NoError(t, h.Cancel(t.Context(), id))

	assert.Equal(t, jobCancelStatus, c.jobStatus(1))
	assert.Equal(t, 1, c.skyCalled("cancel"))

	state, err := h.Wait(t.Context(), id)

	require.NoError(t, err)
	assert.Equal(t, model.JobCanceled, state)
}

func TestCancel_ReportsTheFailureOfSkyCancelAndWaitsForNothing(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.PlanFail("boom", "cancel")
	sky.Plan(queuedJob(7, "gate-n1", "RUNNING"), "queue")

	err := h.Cancel(t.Context(), lostJobID)

	require.ErrorIs(t, err, link.ErrCommand)
	assert.False(t, sky.Called("queue"), "a cancel that failed leaves the job running, and the wait for its end does not start")
}

func TestCancel_AJobThatStaysRunningAfterTheStopLimitIsAnErrorWithTheSkyCommands(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.Plan("", "cancel")
	sky.Plan(queuedJob(7, "gate-n1", "RUNNING"), "queue")
	ssh.Plan("100\n", "sh", "-c")

	err := h.Cancel(t.Context(), lostJobID)

	require.Error(t, err)
	require.ErrorContains(t, err, "sky queue lane-host", "the advice names the queue to read")
	assert.ErrorContains(t, err, "sky cancel lane-host 7")
}

func TestWait_AJobOfAClusterThatIsGoneEndsAsLostAndTheProofIsGone(t *testing.T) {
	t.Parallel()

	h, c := newFakeHost(t, hosttest.Working)
	require.NoError(t, h.Up(t.Context()))

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "sleep 300"})
	require.NoError(t, err)

	c.retire()

	state, err := h.Wait(t.Context(), id)

	assert.Equal(t, model.JobLost, state)
	require.ErrorIs(t, err, host.ErrLost)
	require.ErrorContains(t, err, "may still run", "the advice of a lost job")

	proof, err := h.LostProof(t.Context(), id)

	require.NoError(t, err)
	assert.Equal(t, model.LostGone, proof.Kind)
}

func TestWait_AClusterThatCameBackUnderTheSameNameIsNotReadForTheOldJobNumber(t *testing.T) {
	t.Parallel()

	h, c := newFakeHost(t, hosttest.Working)
	require.NoError(t, h.Up(t.Context()))

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "sleep 300"})
	require.NoError(t, err)

	c.retire()
	require.NoError(t, h.Up(t.Context()))

	other := c.sky().Run(t.Context(), []string{"exec", clusterName, "-d", "-n", "other-run", "--", "sleep 300"})
	require.Zero(t, other.ExitCode)

	state, err := h.Wait(t.Context(), id)

	assert.Equal(t, model.JobLost, state, "number 1 on the new cluster is the job of another run, and its success is not the success of this job")
	require.ErrorIs(t, err, host.ErrLost)

	proof, err := h.LostProof(t.Context(), id)

	require.NoError(t, err)
	assert.Equal(t, model.LostGone, proof.Kind)
	assert.Equal(t, 0, c.skyCalled("cancel"), "nothing cancels the job of the other run")
}

func TestCancel_AJobOfAClusterThatIsGoneOrCameBackIsLostAndNothingIsCanceled(t *testing.T) {
	t.Parallel()

	for name, again := range map[string]bool{"the cluster is gone": false, "the cluster came back": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, c := newFakeHost(t, hosttest.Working)
			require.NoError(t, h.Up(t.Context()))

			id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "sleep 300"})
			require.NoError(t, err)

			c.retire()

			if again {
				require.NoError(t, h.Up(t.Context()))
			}

			require.ErrorIs(t, h.Cancel(t.Context(), id), host.ErrLost)
			assert.Equal(t, 0, c.skyCalled("cancel"))
		})
	}
}

func TestWait_ASkyStatusThatFailsEndsTheWaitWithItsError(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "SUCCEEDED"), "queue")
	sky.PlanFail("boom", "status")

	_, err := h.Wait(t.Context(), lostJobID)

	require.ErrorIs(t, err, link.ErrCommand)
}

func TestWait_ABankThatCannotRunIsAnErrorWithTheFinalStateOfTheJob(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "SUCCEEDED"), "queue")
	ssh.PlanFail("pwd: boom", "pwd")

	state, err := h.Wait(t.Context(), lostJobID)

	require.ErrorContains(t, err, "not banked")
	assert.Equal(t, model.JobSucceeded, state)
}

func TestWait_BanksTheFolderOfTheJobOrTheWholeLoginFolder(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		id     model.JobID
		called []string
	}{
		"a job with a folder":  {model.JobID(jobwait.Job{ID: "h1:7", Nonce: "n", Folder: "/home/lane/clone"}.String()), []string{"lane-host", "test", "-d", "/home/lane/clone"}},
		"a job with no folder": {lostJobID, []string{"lane-host", "pwd", "-P"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, ssh := newJobHost(t)
			sky.Plan(queuedJob(7, "gate-n1", "FAILED"), "queue")
			ssh.Plan("/home/lane\n", "pwd")
			ssh.Plan("", "test", "-d")
			ssh.Plan("", "find")

			state, err := h.Wait(t.Context(), tc.id)

			require.NoError(t, err)
			assert.Equal(t, model.JobFailed, state)
			assert.True(t, ssh.Called(tc.called...), "the bank scans the place that the id names")
		})
	}
}

func TestWait_AJobWithNoFolderIsNotRefusedForTheFolderOfAJobThatRuns(t *testing.T) {
	t.Parallel()

	const folder = "/home/lane/beehest-gate-one-abc"

	for name, tc := range map[string]struct {
		live    string
		refused bool
	}{
		"the other job runs":    {live: folder + "\x00"},
		"the other job is gone": {refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, ssh := newJobHost(t)
			sky.Plan(queuedJob(7, "gate-n1", "SUCCEEDED"), "queue")
			ssh.Plan("/home/lane\n", "pwd")
			ssh.Plan(folder+"/tree/.git\x00", "find")
			ssh.PlanResult(model.CommandResult{ExitCode: 128}, "git")
			ssh.PlanContaining(tc.live, model.JobMarker)

			state, err := h.Wait(t.Context(), lostJobID)

			assert.Equal(t, model.JobSucceeded, state)

			if tc.refused {
				require.ErrorIs(t, err, host.ErrUnbanked)
				assert.ErrorContains(t, err, folder+"/tree")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestWait_ABankOfAFolderThatCannotBeProbedIsAnError(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "SUCCEEDED"), "queue")
	ssh.PlanResult(model.CommandResult{ExitCode: 2, Stderr: "boom"}, "test", "-d")

	_, err := h.Wait(t.Context(), model.JobID(jobwait.Job{ID: "h1:7", Nonce: "n", Folder: "/home/lane/clone"}.String()))

	require.ErrorContains(t, err, "check the folder")
}

func TestObserve_ReadsTheStatusOfTheJobAndTheLogOnlyWhileItRuns(t *testing.T) {
	t.Parallel()

	job := jobwait.Job{ID: "h1:7", Nonce: "n1"}

	for name, tc := range map[string]struct {
		status string
		ssh    string
		state  model.JobState
		size   int64
		calls  int
	}{
		"pending":                        {"PENDING", "", model.JobPending, -1, 1},
		"setting up":                     {"SETTING_UP", "", model.JobPending, -1, 1},
		"succeeded":                      {"SUCCEEDED", "", model.JobSucceeded, -1, 1},
		"running with a log":             {"RUNNING", "120\n", model.JobRunning, 120, 2},
		"running with no log":            {"RUNNING", "-1\n", model.JobRunning, -1, 2},
		"running with a size no number":  {"RUNNING", "many\n", model.JobRunning, -1, 2},
		"running and waiting for a slot": {"RUNNING", "beehest-waiting\n40\n", model.JobPending, -1, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, ssh := newJobHost(t)
			sky.Plan(queuedJob(7, "gate-n1", tc.status), "queue")
			ssh.Plan(tc.ssh, "lane-host", "sh", "-c")

			state, size, err := scheduler{h}.Observe(t.Context(), job)

			require.NoError(t, err)
			assert.Equal(t, tc.state, state)
			assert.Equal(t, tc.size, size)
			assert.Len(t, ssh.Calls, tc.calls-1, "the head node is asked only while the job runs")
		})
	}
}

func TestObserve_TheReadOfARunningJobAsksTheMarkerOfItsNonceAndTheLogOfItsRecord(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "RUNNING"), "queue")
	ssh.Plan("1\n", "sh", "-c")

	_, _, err := scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

	require.NoError(t, err)
	require.Len(t, ssh.Calls, 1)
	assert.Equal(t, []string{".beehest/waiting-n1", "'~/sky_logs/job'"}, ssh.Calls[0][len(ssh.Calls[0])-2:])
}

func TestObserve_ALogReadThatFailsIsNoSizeAndALogReadThatDropsIsADroppedLink(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "RUNNING"), "queue")
	ssh.PlanResult(model.CommandResult{ExitCode: 1}, "sh", "-c")

	state, size, err := scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

	require.NoError(t, err)
	assert.Equal(t, model.JobRunning, state)
	assert.Equal(t, int64(-1), size)

	ssh.PlanResult(model.CommandResult{ExitCode: 255}, "sh", "-c")

	state, _, err = scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

	require.ErrorIs(t, err, link.ErrDropped)
	assert.Equal(t, model.JobRunning, state, "the job runs: only its log read dropped")
}

func TestObserve_AJobThatTheQueueDoesNotListReadsAsDiedAndAClusterWithNoKeyIsADroppedRead(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.Plan(queueEmpty, "queue")

	state, _, err := scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

	require.NoError(t, err)
	assert.Equal(t, model.JobDied, state)

	sky.Plan("Failed to get the job queue for cluster 'lane-host'.\n{}\n", "queue")

	state, _, err = scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

	require.ErrorIs(t, err, link.ErrDropped, "a missing key is a read with no answer, never a job that died")
	assert.Equal(t, model.JobUnknown, state)
}

func TestObserve_AReadOfTheQueueThatFailsOrIsNotRecognizedIsAnErrorThatIsNotADrop(t *testing.T) {
	t.Parallel()

	for name, plan := range map[string]func(sky *proctest.Scripted){
		"the call fails":          func(sky *proctest.Scripted) { sky.PlanFail("boom", "queue") },
		"the answer is no object": func(sky *proctest.Scripted) { sky.Plan("[]", "queue") },
		"the status is unknown":   func(sky *proctest.Scripted) { sky.Plan(queuedJob(7, "gate-n1", "WEIRD"), "queue") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, _ := newJobHost(t)
			plan(sky)

			_, _, err := scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

			require.Error(t, err)
			assert.NotErrorIs(t, err, link.ErrDropped)
		})
	}
}

func TestObserve_ALaunchThatIsNotTheOneOfTheJobIsADroppedReadAndALaunchReadThatFailsIsNot(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "RUNNING"), "queue")
	sky.Plan(`[{"name": "lane-host", "status": "UP", "cluster_hash": "h2"}]`, "status")

	_, _, err := scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

	require.ErrorIs(t, err, link.ErrDropped)
	require.ErrorIs(t, err, host.ErrLost)

	sky.Plan(`[{"name": "other", "status": "UP", "cluster_hash": "h1"}]`, "status")

	_, _, err = scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

	require.ErrorIs(t, err, link.ErrDropped, "a cluster that sky does not list is gone")

	sky.PlanFail("boom", "status")

	_, _, err = scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

	require.ErrorIs(t, err, link.ErrCommand)
	assert.NotErrorIs(t, err, link.ErrDropped)
}

func TestObserve_ReadsTheQueueBeforeTheLaunchHash(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "SUCCEEDED"), "queue")

	_, _, err := scheduler{h}.Observe(t.Context(), jobwait.Job{ID: "h1:7", Nonce: "n1"})

	require.NoError(t, err)
	assert.Equal(t, []string{"queue", "status"}, firstWords(sky), "a cluster that came back between the reads is seen by the second read")
}

func TestStuckAdvice_NamesTheClusterAndTheJobNumber(t *testing.T) {
	t.Parallel()

	h, _, _ := newJobHost(t)

	advice := scheduler{h}.StuckAdvice(jobwait.Job{ID: "h1:7", Nonce: "n1"})

	assert.True(t, strings.Contains(advice, "sky queue lane-host") && strings.Contains(advice, "sky cancel lane-host 7"), advice)
}

func TestLog_ReadsOnlyAJobOfTheClusterThatTheIdNamesAndOnlyAnIdThatSubmitReturned(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "SUCCEEDED"), "queue")
	sky.Plan(`[{"name": "lane-host", "status": "UP", "cluster_hash": "h2"}]`, "status")

	_, err := h.Log(t.Context(), lostJobID)

	require.ErrorIs(t, err, host.ErrLost)

	_, err = h.Log(t.Context(), "7")

	require.ErrorIs(t, err, errBadJobID)
	assert.Empty(t, ssh.Calls, "no log of another run is read")

	sky.Plan(upList, "status")
	ssh.PlanFail("boom", "sh", "-c")

	_, err = h.Log(t.Context(), lostJobID)

	require.ErrorIs(t, err, link.ErrCommand)
}

func TestWaitAndCancel_RefuseAnIdThatSubmitDidNotReturn(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)

	_, err := h.Wait(t.Context(), "7")
	require.ErrorIs(t, err, errBadJobID)

	require.ErrorIs(t, h.Cancel(t.Context(), "h1:7-n;reboot"), errBadJobID)

	_, err = h.LostProof(t.Context(), "7")
	require.ErrorIs(t, err, errBadJobID)

	assert.Empty(t, sky.Calls, "no text that is no job id reaches the sky command line")
	assert.Empty(t, ssh.Calls)
}

func TestWorkRoot_IsTheLoginFolderOfTheHeadNode(t *testing.T) {
	t.Parallel()

	h, _, ssh := newJobHost(t)
	ssh.Plan(loginFolder+"\n", "pwd", "-P")

	root, err := h.WorkRoot(t.Context())

	require.NoError(t, err)
	assert.Equal(t, loginFolder, root)
}

func TestWorkRoot_RefusesAnAnswerThatIsNotOneAbsolutePathAndReportsAFailure(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]string{"relative": "home/lane\n", "two lines": "/a\n/b\n", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, _, ssh := newJobHost(t)
			ssh.Plan(answer, "pwd")

			_, err := h.WorkRoot(t.Context())

			require.ErrorIs(t, err, errWorkRoot)
		})
	}

	h, _, ssh := newJobHost(t)
	ssh.PlanFail("boom", "pwd")

	_, err := h.WorkRoot(t.Context())

	require.ErrorIs(t, err, link.ErrCommand)
}

func TestDrain_MakesTheHostRefuseNewJobsAndResumeTakesThemAgain(t *testing.T) {
	t.Parallel()

	h, c := newFakeHost(t, hosttest.Working)
	require.NoError(t, h.Up(t.Context()))
	require.NoError(t, h.Drain(t.Context(), model.DrainNote{}))

	status, err := h.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.HostDraining, status.State)

	_, err = h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true"})
	require.ErrorIs(t, err, errDraining)
	assert.Equal(t, 0, c.skyCalled("exec"))

	require.NoError(t, h.Resume(t.Context()))

	_, err = h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true"})
	require.NoError(t, err)
}

func TestDrain_ReportsTheFailureOfTheHeadNode(t *testing.T) {
	t.Parallel()

	h, _, ssh := newJobHost(t)
	ssh.PlanFail("boom", "lane-host")

	require.ErrorIs(t, h.Drain(t.Context(), model.DrainNote{}), link.ErrCommand)
	require.ErrorIs(t, h.Resume(t.Context()), link.ErrCommand)
}

func TestSubmit_TwoSubmittersOfOneKeyAtTheSameTimeLeaveOneJobAndGetTheSameId(t *testing.T) {
	t.Parallel()

	c := newFakeCluster(hosttest.Working)
	require.NoError(t, newHostOver(t, c, c.sky()).Up(t.Context()))

	// Each submitter reads the queue and finds no job of the key before either one runs `sky exec`.
	var bothRead sync.WaitGroup

	bothRead.Add(2)

	meet := func(args []string) model.CommandResult {
		if args[0] == "exec" {
			bothRead.Done()
			bothRead.Wait()
		}

		return c.runSky(args)
	}
	first, second := newHostOver(t, c, commandFunc(meet)), newHostOver(t, c, commandFunc(meet))

	spec := model.JobSpec{Name: "gate", Command: neverEnds, Key: "run-1/step-3"}
	ids := make([]model.JobID, 2)
	errs := make([]error, 2)

	var done sync.WaitGroup

	for i, h := range []*Host{first, second} {
		done.Go(func() { ids[i], errs[i] = h.Submit(t.Context(), spec) })
	}

	done.Wait()

	require.NoError(t, errors.Join(errs...))
	assert.Equal(t, 2, c.skyCalled("exec"), "both submitters started a job")
	assert.Equal(t, 1, c.jobsNamed("gate-"+jobwait.KeyDigest(spec.Key)), "the younger job is canceled")
	assert.Equal(t, ids[0], ids[1], "both submitters hold the job that is left")
	assert.Equal(t, "RUNNING", c.jobStatus(1), "the older job is the one that stays")
}

func TestSubmit_ADuplicateJobThatCannotBeCanceledIsAnError(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	name := "gate-n1"
	sky.Plan("", "exec")
	sky.Plan(`{"lane-host": [{"job_id": 4, "job_name": "`+name+`", "status": "RUNNING"}, {"job_id": 3, "job_name": "`+name+`", "status": "RUNNING"}]}`, "queue")
	sky.PlanFail("boom", "cancel")

	_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: "true"})

	require.ErrorIs(t, err, link.ErrCommand)
	assert.True(t, sky.Called("cancel", clusterName, "4", "-y"), "the job with the higher number is the one that goes")
	assert.False(t, sky.Called("cancel", clusterName, "3"))
}

func TestSubmit_AClusterReplacedWhileTheJobIsPlacedIsRefusedAndItsJobIsNotNamedByTheOldHash(t *testing.T) {
	t.Parallel()

	c := newFakeCluster(hosttest.Working)

	var queued bool

	replace := func(args []string) model.CommandResult {
		result := c.runSky(args)
		if args[0] == "queue" && !queued && c.skyCalled("exec") > 0 {
			queued = true

			c.retire()
			c.runSky([]string{"launch"})
		}

		return result
	}
	h := newHostOver(t, c, commandFunc(replace))
	require.NoError(t, h.Up(t.Context()))

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: neverEnds})

	require.ErrorIs(t, err, errLaunchChanged)
	require.NotErrorIs(t, err, host.ErrLost)
	assert.Empty(t, id)
}

func TestSubmit_ALaunchReadThatFailsAfterTheJobIsPlacedIsItsOwnError(t *testing.T) {
	t.Parallel()

	c := newFakeCluster(hosttest.Working)

	var statuses int

	failSecond := func(args []string) model.CommandResult {
		if args[0] == "status" {
			if statuses++; statuses == 2 {
				return failed("boom")
			}
		}

		return c.runSky(args)
	}
	h := newHostOver(t, c, commandFunc(failSecond))
	require.NoError(t, h.Up(t.Context()))

	statuses = 0

	_, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: neverEnds})

	require.ErrorIs(t, err, link.ErrCommand)
	assert.NotErrorIs(t, err, errLaunchChanged)
}

func TestSubmit_ADuplicateThatFailedToCancelIsCanceledByTheNextSubmitOfTheKey(t *testing.T) {
	t.Parallel()

	h, sky, _ := newJobHost(t)
	name := "gate-" + jobwait.KeyDigest("run-1/step-3")
	sky.Plan(`{"lane-host": [{"job_id": 4, "job_name": "`+name+`", "status": "RUNNING"}, {"job_id": 3, "job_name": "`+name+`", "status": "RUNNING"}]}`, "queue")
	sky.PlanFail("boom", "cancel")

	spec := model.JobSpec{Name: "gate", Command: "true", Key: "run-1/step-3"}

	_, err := h.Submit(t.Context(), spec)
	require.ErrorIs(t, err, link.ErrCommand)

	sky.Plan("", "cancel")

	id, err := h.Submit(t.Context(), spec)

	require.NoError(t, err)
	assert.Equal(t, model.JobID("h1:3-"+jobwait.KeyDigest("run-1/step-3")), id)
	assert.False(t, sky.Called("exec"), "the queue holds the job of the key, so none starts")
	assert.Equal(t, 2, countCalls(sky, "cancel", clusterName, "4", "-y"), "the second Submit cancels the copy that the first one left")
}

// countCalls is the number of calls whose arguments hold the words in a row.
func countCalls(sky *proctest.Scripted, words ...string) int {
	count := 0

	for _, call := range sky.Calls {
		for start := 0; start+len(words) <= len(call); start++ {
			if slices.Equal(call[start:start+len(words)], words) {
				count++

				break
			}
		}
	}

	return count
}
