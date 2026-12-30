package proc_test

import (
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc"
)

// A kill that did not see the end of the job looks again. It names each process that still runs in the group and signals none of them.
func TestKillGroupID_NamesAProcessThatStillRunsAfterTheKillAndSignalsNone(t *testing.T) {
	cmd, other := startSleep(t), startSleep(t)
	t.Setenv("PATH", fakePs(t, cmd.Process.Pid, other.Process.Pid, "echo no process", `echo "$other 1 $job R"`))

	err := proc.KillGroupID(cmd.Process.Pid)

	var left *proc.LeftError

	require.ErrorAs(t, err, &left)
	require.ErrorContains(t, err, "stop them yourself: "+strconv.Itoa(other.Process.Pid))
	require.NoError(t, left.Unwrap(), "the looks ran past their end")
	requireEnds(t, cmd)
	require.NoError(t, other.Process.Signal(syscall.SIGTERM))
	requireEnds(t, other)

	status, ok := other.ProcessState.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	assert.Equal(t, syscall.SIGTERM, status.Signal(), "the kill reached a program that it did not start")
}

// The last look also names a process of a group below the job: a group that the look before showed and killed, and a group that a look stopped, because it
// moved, and that ps then left out.
func TestKillGroupID_NamesAProcessOfAGroupBelowTheJob(t *testing.T) {
	below := `echo "$other $job $other R"`

	for name, looks := range map[string][]string{
		"of the look before": {`printf '%s\n' "$job 1 $job T" "$other $job $other T"`, "echo no process", below},
		"stopped and left out by ps": {
			`printf '%s\n' "$job 1 $job T" "$other $job $other R"`, `echo "$job 1 $job T"`, "echo no process", below,
		},
	} {
		t.Run(name, func(t *testing.T) {
			cmd, other := startSleep(t), startSleep(t)
			t.Setenv("PATH", fakePs(t, cmd.Process.Pid, other.Process.Pid, looks...))

			err := proc.KillGroupID(cmd.Process.Pid)

			require.ErrorContains(t, err, "stop them yourself: "+strconv.Itoa(other.Process.Pid))
			requireEnds(t, cmd)
			requireEnds(t, other)
		})
	}
}

// The last look ends the doubt of an earlier look, and a zombie is no process that runs.
func TestKillGroupID_IsCleanWhenTheLastLookShowsNoRunningProcess(t *testing.T) {
	for name, look := range map[string]string{"no process": "exit 0", "a zombie": `echo "$job 1 $job Z"`} {
		t.Run(name, func(t *testing.T) {
			cmd := startSleep(t)
			t.Setenv("PATH", fakePs(t, cmd.Process.Pid, 0, "echo no process", look))

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
			requireEnds(t, cmd)
		})
	}
}
