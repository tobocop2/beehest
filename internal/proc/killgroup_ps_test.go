package proc_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

// The kill ends the job whatever ps prints: a line that is no process, no process at all, a job that never stands still, or nothing for a long time. It
// returns a LeftError when ps did not show the end of the job.
//
// A ps that gives no answer can be killed before it records its call, so the count of calls is an upper bound there. The time proves the last
// look: its deadline is 3.9 seconds after the start of the kill, and a kill with no last look ends after 2 or 3 seconds.
func TestKillGroupID_EndsTheJobWhateverPsPrints(t *testing.T) {
	for _, c := range []struct {
		name, look string
		least      time.Duration
		looks      int
		clean      bool
	}{
		{"a line that is no process", "echo no process", 0, 2, false},
		{"no process", "exit 0", 0, 1, true},
		{"a job that never stands still", `echo "$job 1 $job R"`, 2 * time.Second, 0, false},
		{"no answer", "exec /bin/sleep 60", 3800 * time.Millisecond, 2, false},
		{"no answer from a child of ps", "/bin/sleep 40; exit 0", 3800 * time.Millisecond, 2, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := startSleep(t)
			dir := fakePs(t, cmd.Process.Pid, 0, c.look)
			t.Setenv("PATH", dir)

			begin := time.Now()

			err := proc.KillGroupID(cmd.Process.Pid)

			assert.GreaterOrEqual(t, time.Since(begin), c.least)
			assert.Less(t, time.Since(begin), proc.KillLimit)
			requireClean(t, c.clean, err)
			requireEnds(t, cmd)
			assert.False(t, proc.GroupLives(cmd.Process.Pid))

			switch looks := looksIn(t, dir); {
			case c.least >= 3*time.Second:
				assert.LessOrEqual(t, looks, c.looks, "a look started after the last one")
			case c.looks > 0:
				assert.Equal(t, c.looks, looks)
			default:
				assert.Greater(t, looks, 2, "a job that never stands still is looked at until the time is used up")
			}
		})
	}
}

// An engine that takes over a database waits for KillLimit, so a kill with a slow ps has to end in it. The last look of each case gives no answer, and a child
// of ps holds the output. Three looks of 0.7 seconds take more than the 2 seconds in which a look of the job can start, so the fourth one is the last look
// after the kill.
func TestKillGroupID_ASlowKillEndsWithinItsLimit(t *testing.T) {
	const silent = "/bin/sleep 40; exit 0"

	slow := func(seconds string) string { return "/bin/sleep " + seconds + `; echo "$job 1 $job R"` }

	for _, c := range []struct {
		name  string
		looks []string
		least time.Duration
		most  int
	}{
		{"a slow look and then no answer", []string{slow("1.2"), silent}, 4200 * time.Millisecond, 2},
		{"slow looks until no look of the job can start", []string{slow("0.7"), slow("0.7"), slow("0.7"), silent}, 2 * time.Second, 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := startSleep(t)
			dir := fakePs(t, cmd.Process.Pid, 0, c.looks...)
			t.Setenv("PATH", dir)

			begin := time.Now()

			err := proc.KillGroupID(cmd.Process.Pid)

			took := time.Since(begin)

			requireClean(t, false, err)

			assert.GreaterOrEqual(t, took, c.least)
			assert.Less(t, took, proc.KillLimit)
			requireEnds(t, cmd)
			assert.LessOrEqual(t, looksIn(t, dir), c.most, "a look started too late")
		})
	}
}

// ps can miss a process in one look, and the system can give the number of a dead child to a stranger. Each case names what the looks show of the job and
// of one other group, and whether the kill ends that group. The last look repeats. The number 99999999 is a member that is not the leader, and 99999998
// leads a group between the job and the other group.
func TestKillGroupID_JudgesAGroupByAllLooks(t *testing.T) {
	const (
		still  = `echo "$job 1 $job T"`
		moving = `echo "$job 1 $job R"`
		dead   = `echo "$job 1 $job Z"`
		child  = `; echo "$other $job $other S"`
		gone   = `; echo "$other $job $other Z"`
		member = `; echo "99999999 1 $other S"`
		reused = `; echo "$other 1 $other S"`
		below  = `; echo "$other 99999998 $other S"; echo "99999998 $job 99999998 S"`
	)

	for _, c := range []struct {
		name  string
		looks []string
		ends  bool
	}{
		{"a child that the first look misses", []string{still, still + child, still + gone}, true},
		{"a group below a child that a later row shows", []string{still + below, still}, true},
		{"a child that is only stopped when ps shows nothing more", []string{still + child, "exit 0"}, true},
		{"a member whose dead leader is not in the table", []string{still + gone, still + member, still}, true},
		{"a stranger with the number of a dead child", []string{still + gone, still + reused}, false},
		{"a stranger in a group from before the job moved", []string{still + gone, moving, still + member}, false},
		{"a group after the end of the job", []string{dead + child}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd, other := startSleep(t), startSleep(t)
			t.Setenv("PATH", fakePs(t, cmd.Process.Pid, other.Process.Pid, c.looks...))

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
			requireEnds(t, cmd)

			// TERM ends only a program that the kill did not reach: a killed one ended with KILL, and a stopped one does not take it.
			want := syscall.SIGKILL
			if !c.ends {
				want = syscall.SIGTERM
				require.NoError(t, other.Process.Signal(want))
			}

			requireEnds(t, other)

			status, ok := other.ProcessState.Sys().(syscall.WaitStatus)
			require.True(t, ok)
			assert.Equal(t, want, status.Signal())
		})
	}
}

// The first look waits until the job stands still. ps has 2 seconds for its answer, so a job that nobody stopped before leaves no file.
func TestKillGroupID_StopsTheJobBeforeTheFirstLook(t *testing.T) {
	ps, err := exec.LookPath("ps")
	require.NoError(t, err)

	cmd := startSleep(t)
	dir := fakePs(t, cmd.Process.Pid, 0, `until case $(`+ps+` -o stat= -p $job) in T*) true ;; *) false ;; esac; do :; done; echo > "${0%/*}/stopped"; echo "$job 1 $job T"`)
	t.Setenv("PATH", dir)

	require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
	requireEnds(t, cmd)
	assert.FileExists(t, filepath.Join(dir, "stopped"))
}

// A group that still moves, or that has a running group below it, is stopped before it is killed. The second look waits until the signal of the first one shows
// in the state of the program, and keeps that state.
func TestKillGroupID_StopsAGroupThatCanStartOrHideAnother(t *testing.T) {
	const (
		still = `echo "$job 1 $job T"; `
		held  = `echo "$other $job $other T"; `
	)

	for _, c := range []struct{ name, look, state string }{
		{"a group that moves", `echo "$other $job $other S"`, "T"},
		{"a group with a group below it", held + `echo "99999998 $other 99999998 T"`, "T"},
		{"a group that stands still", held + `echo "99999999 $other $other T"`, "Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ps, err := exec.LookPath("ps")
			require.NoError(t, err)

			cmd, other := startSleep(t), startSleep(t)
			keep := `while s=$(` + ps + ` -o stat= -p $other); do case $s in T*|Z*) echo "$s" > "${0%/*}/state"; break ;; esac; done; `
			dir := fakePs(t, cmd.Process.Pid, other.Process.Pid, still+c.look, keep+still, still)
			t.Setenv("PATH", dir)

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
			requireEnds(t, cmd)
			requireEnds(t, other)

			state, err := os.ReadFile(filepath.Join(dir, "state")) //nolint:gosec // a file of the test
			require.NoError(t, err)
			assert.Equal(t, c.state, string(state[:1]))
		})
	}
}

// requireClean fails unless the kill returned nil for a clean end and a LeftError for any other.
func requireClean(t *testing.T, clean bool, err error) {
	t.Helper()

	if clean {
		require.NoError(t, err)

		return
	}

	var left *proc.LeftError

	require.ErrorAs(t, err, &left)
}

// startSleep starts a program in a group of its own, and ends it with the test.
func startSleep(t *testing.T) *exec.Cmd {
	t.Helper()

	cmd := proc.GroupCommand(t.Context(), "sleep", []string{"60"}, t.TempDir())
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill() //nolint:errcheck // the test can have ended it
		_ = cmd.Wait()         //nolint:errcheck // a killed program ends with an error
	})

	return cmd
}

// fakePs makes a folder that holds only a ps, and returns it for the PATH of the test. Each call of ps runs the next look, a shell text that knows the ids as
// $job and $other, and the last look repeats. The file looks holds one line for each call.
func fakePs(t *testing.T, job, other int, looks ...string) string {
	t.Helper()

	dir := t.TempDir()
	last := len(looks) - 1

	var script strings.Builder

	fmt.Fprintf(&script, "#!/bin/sh\njob=%d other=%d\nn=0; while read -r _; do n=$((n+1)); done < \"${0%%/*}/looks\"; echo 1 >> \"${0%%/*}/looks\"\ncase $n in\n", job, other)

	for i, look := range looks[:last] {
		fmt.Fprintf(&script, "%d) %s ;;\n", i, look)
	}

	fmt.Fprintf(&script, "*) %s ;;\nesac\n", looks[last])

	require.NoError(t, os.WriteFile(filepath.Join(dir, "looks"), nil, 0o600))
	require.NoError(t, exectest.Write(filepath.Join(dir, "ps"), script.String()))

	return dir
}

// looksIn is the number of calls of the ps that fakePs wrote into dir. Each call appends its line: a call that the kill ends cannot take away the lines of
// the calls before it, as it can when it writes the file again.
func looksIn(t *testing.T, dir string) int {
	t.Helper()

	return len(idsIn(t, filepath.Join(dir, "looks")))
}
