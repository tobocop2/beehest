package ssh_test

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	failed  = 1
	dropped = 255
)

// machineWith returns a machine whose commands that start with a key of fail exit with the status, and whose commands that start with a key of say print the text.
func machineWith(fail map[string]int, say map[string]string) *sshtest.Machine {
	m := sshtest.New(hosttest.Working)
	m.Fail, m.Say = fail, say

	return m
}

func TestUp_EachStepThatFailsIsAnErrorThatKeepsItsCause(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		fail map[string]int
		say  map[string]string
		is   error
	}{
		"loginctl fails":      {fail: map[string]int{"loginctl": failed}, is: link.ErrCommand},
		"loginctl drops":      {fail: map[string]int{"loginctl": dropped}, is: link.ErrDropped},
		"loginctl says junk":  {say: map[string]string{"loginctl": "junk\n"}, is: nil},
		"the manager drops":   {fail: map[string]int{"systemctl --user is-system-running": dropped}, is: link.ErrDropped},
		"the manager stopped": {say: map[string]string{"systemctl --user is-system-running": "stopped\n"}, is: ssh.ErrSystemd},
		"the version fails":   {fail: map[string]int{"systemd-run --version": failed}, is: link.ErrCommand},
		"mkdir fails":         {fail: map[string]int{"mkdir": failed}, is: link.ErrCommand},
		"the root is missing": {fail: map[string]int{"test -d": failed}, is: link.ErrCommand},
	}

	for name, tc := range cases {
		h, _, _ := newHost(t, machineWith(tc.fail, tc.say), config())

		err := h.Up(t.Context())

		require.Error(t, err, name)

		if tc.is != nil {
			require.ErrorIs(t, err, tc.is, name)
		}
	}
}

func TestUp_ADegradedUserManagerStillRunsJobs(t *testing.T) {
	t.Parallel()

	h, _, _ := newHost(t, machineWith(nil, map[string]string{"systemctl --user is-system-running": "degraded\n"}), config())

	require.NoError(t, h.Up(t.Context()))
}

func TestStatus_ACommandThatFailsIsAnErrorAndADropIsAbsent(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		command string
		root    string
		status  int
	}{
		"the login folder": {command: "pwd", root: "", status: failed},
		"df":               {command: "sh -c beehest_df", root: sshtest.Root + "/work", status: failed},
		"the drain marker": {command: "sh", root: sshtest.Root + "/work", status: 2},
	} {
		cfg := configRoot(tc.root)

		h, _, _ := newHost(t, machineWith(map[string]int{tc.command: tc.status}, nil), cfg)
		_, err := h.Status(t.Context())
		require.Error(t, err, name)

		h, _, _ = newHost(t, machineWith(map[string]int{tc.command: dropped}, nil), cfg)
		got, err := h.Status(t.Context())
		require.NoError(t, err, name)
		assert.Equal(t, model.HostAbsent, got.State, name)
	}
}

func TestStatus_ADrainMarkerTestThatExitsWithAnotherStatusIsAnError(t *testing.T) {
	t.Parallel()

	h, _, _ := newHost(t, machineWith(map[string]int{"sh": 2}, nil), config())

	_, err := h.Status(t.Context())

	require.ErrorIs(t, err, link.ErrCommand)
}

func TestSubmit_AStepThatFailsIsAnErrorAndStartsNoUnit(t *testing.T) {
	t.Parallel()

	for _, fail := range []map[string]int{{"test -d": failed}, {"sh": failed}, {"mkdir": failed}} {
		m := machineWith(fail, nil)
		h, _, _ := newHost(t, m, config())

		_, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: "x"})

		require.Error(t, err, fail)
		assert.Empty(t, m.Units)
	}
}

func TestLog_AFailedReadOfTheLogIsAnErrorAndNeverAnEmptyLog(t *testing.T) {
	t.Parallel()

	m := machineWith(map[string]int{"tail": failed}, nil)
	h, _, _ := newHost(t, m, config())

	out, err := h.Log(t.Context(), "beehest-x")

	require.Error(t, err)
	assert.Empty(t, out)
}

func TestACallThatNeedsTheWorkRootFailsWhenTheRootCannotBeRead(t *testing.T) {
	t.Parallel()

	m := machineWith(map[string]int{"test -d": failed}, nil)
	h, _, _ := newHost(t, m, config())

	_, err := h.Log(t.Context(), "beehest-x")
	require.Error(t, err)

	state, err := h.Wait(t.Context(), "beehest-x")
	require.Error(t, err)
	assert.Equal(t, model.JobUnknown, state)

	require.Error(t, h.Cancel(t.Context(), "beehest-x"))
	require.Error(t, h.Drain(t.Context(), model.DrainNote{}))
	require.Error(t, h.Resume(t.Context()))

	bare, err := ssh.New("gates", config(), m.SSH())
	require.NoError(t, err)
	require.Error(t, bare.Teardown(t.Context()), "the default bank needs the work root")
}

func TestDrainAndResume_AFailedCommandIsAnError(t *testing.T) {
	t.Parallel()

	h, _, _ := newHost(t, machineWith(map[string]int{"sh -c printf": failed}, nil), config())
	require.ErrorIs(t, h.Drain(t.Context(), model.DrainNote{}), link.ErrCommand)

	h, _, _ = newHost(t, machineWith(map[string]int{"rm": failed}, nil), config())
	require.ErrorIs(t, h.Resume(t.Context()), link.ErrCommand)
}

func TestWait_APollThatFailsEndsAsUnknownWithTheError(t *testing.T) {
	t.Parallel()

	m := machineWith(nil, nil)
	h, _, _ := newHost(t, m, config())

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: "x"})
	require.NoError(t, err)

	m.Fail = map[string]int{"sh": 3}

	state, err := h.Wait(t.Context(), id)

	require.ErrorIs(t, err, link.ErrCommand)
	assert.Equal(t, model.JobUnknown, state)
}

func TestWait_TheLostAfterOfTheHostConfigSetsWhenADroppedLinkEndsTheWait(t *testing.T) {
	t.Parallel()

	m := machineWith(nil, nil)
	cfg := config()
	cfg.LostAfter = time.Minute
	h, _, clock := newHost(t, m, cfg)

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: "x"})
	require.NoError(t, err)

	m.Fail = map[string]int{"sh": dropped}
	start := clock.now

	state, err := h.Wait(t.Context(), id)

	require.ErrorIs(t, err, host.ErrLost)
	assert.Equal(t, model.JobLost, state)
	assert.Less(t, clock.now.Sub(start), 2*time.Minute, "the wait ended at the one minute of the config and not at the default of five")
}

func TestCancel_AStepThatFailsIsAnError(t *testing.T) {
	t.Parallel()

	for name, fail := range map[string]map[string]int{
		"the marker":        {"touch": failed},
		"the stop":          {"systemctl --user stop": failed},
		"a stop that drops": {"systemctl --user stop": dropped},
		"the unit end":      {"systemctl --user reset-failed": dropped},
	} {
		m := machineWith(nil, nil)
		h, _, _ := newHost(t, m, config())

		id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: "x"})
		require.NoError(t, err)

		m.Fail = fail

		require.Error(t, h.Cancel(t.Context(), id), name)
	}
}

func TestWait_AUnitThatCannotBeEndedAfterTheBankIsAnErrorWithTheState(t *testing.T) {
	t.Parallel()

	for _, fail := range []map[string]int{{"systemctl --user reset-failed": dropped}, {"systemctl --user stop": failed}} {
		m := machineWith(nil, nil)
		h, _, _ := newHost(t, m, config())

		id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: hosttest.PassingCommand})
		require.NoError(t, err)

		m.Fail = fail

		state, err := h.Wait(t.Context(), id)

		require.Error(t, err, fail)
		assert.Equal(t, model.JobSucceeded, state)
	}
}

func TestCancel_AUnitThatKeepsRunningAfterTheStopEndsWithAdviceToStopItByHand(t *testing.T) {
	t.Parallel()

	m := machineWith(nil, nil)
	h, bank, _ := newHost(t, m, config())

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: "x"})
	require.NoError(t, err)

	m.Units[string(id)].Live = 1 << 20
	m.Units[string(id)].Lingers = 1 << 20

	err = h.Cancel(t.Context(), id)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "systemctl --user status "+string(id))
	assert.Empty(t, bank.calls, "work that a running job may still write is not banked")
}

func TestTeardown_WithTheDefaultBankScansTheMachineForRepositories(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)

	h, err := ssh.New("gates", config(), m.SSH())
	require.NoError(t, err)

	err = h.Teardown(t.Context())

	require.Error(t, err, "the fake machine has no find, so the scan fails and the work counts as unbanked")
	assert.NotZero(t, calledWith(m, "find"))
	assert.NotErrorIs(t, err, host.ErrNoRepos)
}

func TestWait_APollWithAValueTheTableDoesNotListIsAnError(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{
		"LoadState=masked\nActiveState=inactive\nSubState=dead\nResult=success\nExecMainCode=0\nExecMainStatus=0\n",
		"beehest-size x\n" + sshtest.Running,
	} {
		m := machineWith(nil, nil)
		h, _, _ := newHost(t, m, config())

		id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: "x"})
		require.NoError(t, err)

		m.Units[string(id)].Raw = []string{raw}

		_, err = h.Wait(t.Context(), id)

		require.Error(t, err, raw)
	}
}

func TestWait_AKillThatFailsDoesNotFailTheWaitAndIsNamedWhenTheBankFails(t *testing.T) {
	t.Parallel()

	for name, status := range map[string]int{"fails": failed, "drops": dropped, "finds no unit": 5} {
		m := machineWith(map[string]int{"systemctl --user kill": status}, nil)
		h, bank, _ := newHost(t, m, config())

		id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: hosttest.PassingCommand})
		require.NoError(t, err)

		state, err := h.Wait(t.Context(), id)

		require.NoError(t, err, name)
		assert.Equal(t, model.JobSucceeded, state, name)
		assert.Equal(t, 1, calledWith(m, "systemctl --user stop"), name)

		bank.err = assert.AnError
		id, err = h.Submit(t.Context(), model.JobSpec{Name: "y", Command: hosttest.PassingCommand})
		require.NoError(t, err)

		_, err = h.Wait(t.Context(), id)

		require.ErrorIs(t, err, assert.AnError, name)

		if status != 5 {
			require.ErrorContains(t, err, "could not be killed", name)
		}
	}
}

func TestWait_AKillThatFailsWhileTheBankWorksIsLoggedWithTheJob(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	m := machineWith(map[string]int{"systemctl --user kill": failed}, nil)
	h, _, _ := newHost(t, m, config(), ssh.WithLogger(slog.New(slog.NewTextHandler(&out, nil))))

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "x", Command: hosttest.PassingCommand})
	require.NoError(t, err)

	state, err := h.Wait(t.Context(), id)

	require.NoError(t, err)
	assert.Equal(t, model.JobSucceeded, state)
	assert.Contains(t, out.String(), "level=WARN")
	assert.Contains(t, out.String(), "the processes of job beehest-n1 could not be killed")
}

func TestLogPath_NamesTheLogFileOfTheJobAndRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()

	h, _, _ := newHost(t, machineWith(nil, nil), config())

	path, err := h.LogPath(t.Context(), "beehest-x")

	require.NoError(t, err)
	assert.Equal(t, sshtest.Root+"/work/.beehest/beehest-x.log", path)

	_, err = h.LogPath(t.Context(), "x; rm -rf y")
	require.Error(t, err)

	unread, _, _ := newHost(t, machineWith(map[string]int{"test -d": failed}, nil), config())
	_, err = unread.LogPath(t.Context(), "beehest-x")
	require.Error(t, err)
}
