package proc_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

// The kill ends the job whatever ps prints: a line that is no process, no process at all, a job that never stands still, or nothing for a long time.
func TestKillGroupID_EndsTheJobWhateverPsPrints(t *testing.T) {
	for _, c := range []struct {
		name, look string
		least      time.Duration
		once       bool
	}{
		{"a line that is no process", "echo no process", 0, true},
		{"no process", "exit 0", 0, true},
		{"a job that never stands still", `echo "$job 1 $job R"`, 2 * time.Second, false},
		{"no answer", "exec /bin/sleep 60", 2 * time.Second, true},
		{"no answer from a child of ps", "/bin/sleep 40; exit 0", 3 * time.Second, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := startSleep(t)
			dir := fakePs(t, cmd.Process.Pid, 0, c.look)
			t.Setenv("PATH", dir)

			begin := time.Now()

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
			assert.GreaterOrEqual(t, time.Since(begin), c.least)
			assert.Less(t, time.Since(begin), 30*time.Second)
			requireEnds(t, cmd)
			assert.False(t, proc.GroupLives(cmd.Process.Pid))
			assert.Equal(t, c.once, idsIn(t, filepath.Join(dir, "looks"))[0] == 1, "a table that shows no job needs no second look")
		})
	}
}

// An engine that takes over a database waits for KillLimit, so a kill with a slow ps has to end in it. The last look of each case gives no answer, and a child
// of ps holds the output. Three looks of 0.7 seconds take more than the 2 seconds in which a look can start, so the fourth one never starts.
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
		{"slow looks until no look can start", []string{slow("0.7"), slow("0.7"), slow("0.7"), silent}, 2 * time.Second, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := startSleep(t)
			dir := fakePs(t, cmd.Process.Pid, 0, c.looks...)
			t.Setenv("PATH", dir)

			begin := time.Now()

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))

			took := time.Since(begin)

			assert.GreaterOrEqual(t, took, c.least)
			assert.Less(t, took, proc.KillLimit)
			requireEnds(t, cmd)
			assert.LessOrEqual(t, idsIn(t, filepath.Join(dir, "looks"))[0], c.most, "a look started too late")
		})
	}
}

// ps can miss a process in one look, and the system can give the number of a dead child to a stranger. Each case names what the looks show of the job and
// of one other group, and whether the kill ends that group. The last look repeats. The number 99999999 is a member that is not the leader.
func TestKillGroupID_JudgesAGroupByAllLooks(t *testing.T) {
	const (
		still  = `echo "$job 1 $job T"`
		moving = `echo "$job 1 $job R"`
		dead   = `echo "$job 1 $job Z"`
		child  = `; echo "$other $job $other S"`
		gone   = `; echo "$other $job $other Z"`
		member = `; echo "99999999 1 $other S"`
		reused = `; echo "$other 1 $other S"`
	)

	for _, c := range []struct {
		name  string
		looks []string
		ends  bool
	}{
		{"a child that the first look misses", []string{still, still + child, still + gone}, true},
		{"a member whose dead leader is not in the table", []string{still + gone, still + member, still}, true},
		{"a stranger with the number of a dead child", []string{still + gone, still + reused}, false},
		{"a stranger in a group from before the job moved", []string{still + gone, moving, still + member}, false},
		{"a group after the end of the job", []string{dead + child}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ps, err := exec.LookPath("ps")
			require.NoError(t, err)

			cmd, other := startSleep(t), startSleep(t)
			t.Setenv("PATH", fakePs(t, cmd.Process.Pid, other.Process.Pid, c.looks...))

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
			requireEnds(t, cmd)

			// A killed program that nothing waited for is a zombie, so its state says whether it runs.
			ended := func() bool {
				state, err := exec.CommandContext(t.Context(), ps, "-o", "stat=", "-p", strconv.Itoa(other.Process.Pid)).Output() //nolint:gosec // the id is an integer

				return err == nil && strings.Contains(string(state), "Z")
			}
			if c.ends {
				assert.Eventually(t, ended, 10*time.Second, 10*time.Millisecond, "the group outlives the kill")
			} else {
				assert.Never(t, ended, 200*time.Millisecond, 10*time.Millisecond, "the kill ended a program that is not of the job")
			}
		})
	}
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
// $job and $other, and the last look repeats. The file looks holds the count of the calls.
func fakePs(t *testing.T, job, other int, looks ...string) string {
	t.Helper()

	dir := t.TempDir()
	last := len(looks) - 1

	var script strings.Builder

	fmt.Fprintf(&script, "#!/bin/sh\njob=%d other=%d\nread -r n < \"${0%%/*}/looks\"; echo $((n + 1)) > \"${0%%/*}/looks\"\ncase $n in\n", job, other)

	for i, look := range looks[:last] {
		fmt.Fprintf(&script, "%d) %s ;;\n", i, look)
	}

	fmt.Fprintf(&script, "*) %s ;;\nesac\n", looks[last])

	require.NoError(t, os.WriteFile(filepath.Join(dir, "looks"), []byte("0\n"), 0o600))
	require.NoError(t, exectest.Write(filepath.Join(dir, "ps"), script.String()))

	return dir
}
