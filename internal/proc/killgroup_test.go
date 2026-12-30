package proc_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc"
)

// forkingChild is a job whose child leads a group of its own, as `timeout` does, and starts a process each 5 ms. Each process writes its id to the
// file of the first argument when it starts, and ends by itself after 20 seconds. The job waits for its child, as the wrap of a step does.
const forkingChild = `perl -e '
sub note { open my $f, ">>", $ARGV[0] or die; syswrite $f, "$$\n" }
setpgrp 0, 0; note();
for (1 .. 1000) { if (!fork) { note(); sleep 20; exit } select undef, undef, undef, 0.005 }' "$1" & wait`

// startJob starts a job in a group of its own, as the engine does, and returns it when the file holds at least the given count of ids.
func startJob(t *testing.T, script, file string, count int, more ...string) *exec.Cmd {
	t.Helper()

	cmd := proc.GroupCommand(t.Context(), "sh", append([]string{"-c", script, "sh", file}, more...), t.TempDir())
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = proc.KillGroupID(cmd.Process.Pid) //nolint:errcheck // the job of a passed test is gone
		_ = cmd.Wait()                        //nolint:errcheck // a killed job ends with an error
	})
	require.Eventually(t, func() bool { return len(idsIn(t, file)) >= count }, 20*time.Second, 5*time.Millisecond)

	return cmd
}

// requireEnds waits for a killed job. A job that is only stopped fails the test and is killed here.
func requireEnds(t *testing.T, cmd *exec.Cmd) {
	t.Helper()

	stuck := time.AfterFunc(10*time.Second, func() {
		assert.Fail(t, "the job outlives the kill")

		_ = cmd.Process.Kill() //nolint:errcheck // the test failed already
	})
	defer stuck.Stop()

	require.Error(t, cmd.Wait())
}

// idsIn returns the process ids that the file holds, one on each line.
func idsIn(t *testing.T, file string) []int {
	t.Helper()

	data, err := os.ReadFile(file) //nolint:gosec // the file that the job of this test writes
	if err != nil {
		return nil
	}

	var ids []int

	for _, line := range strings.Fields(string(data)) {
		id, err := strconv.Atoi(line)
		require.NoError(t, err)

		ids = append(ids, id)
	}

	return ids
}

// One KILL to a group can miss a child on macOS: the system lists the members first, and a process that starts at that moment is not on the list.
func TestKillGroupID_EndsEachProcessOfAGroupThatAChildLeads(t *testing.T) {
	t.Parallel()

	for run := range 24 {
		t.Run(strconv.Itoa(run), func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "ids")
			cmd := startJob(t, forkingChild, file, 5+run)

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
			requireEnds(t, cmd)

			group := idsIn(t, file)[0]
			t.Cleanup(func() {
				if proc.GroupLives(group) {
					_ = syscall.Kill(-group, syscall.SIGKILL) //nolint:errcheck // what a failed test leaves
				}
			})
			assert.Eventually(t, func() bool { return !proc.GroupLives(group) }, time.Second, 10*time.Millisecond, "a process of the group outlives the kill")
		})
	}
}

// The parent of a group can be any member of the job or of a group below it, and its leader can ignore a softer signal than KILL.
func TestKillGroupID_EndsAGroupWhoeverStartsItAndWhateverItIgnores(t *testing.T) {
	t.Parallel()

	const leads = `setpgrp 0, 0; open my $f, ">", $ARGV[0] or die; syswrite $f, "$$\n"; sleep 20`

	for _, c := range []struct{ name, job, program string }{
		{"a child of the second shell of the job", `sh -c 'perl -e "$2" "$1" & wait' sh "$1" "$2" & wait`, leads},
		{"a child of a child that leads a group", `perl -e 'setpgrp 0, 0; system "perl", "-e", $ARGV[1], $ARGV[0]' "$1" "$2" & wait`, leads},
		{"a child that ignores TERM", `perl -e "$2" "$1" & wait`, `$SIG{TERM} = "IGNORE"; ` + leads},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "ids")
			cmd := startJob(t, c.job, file, 1, c.program)

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
			requireEnds(t, cmd)

			group := idsIn(t, file)[0]
			t.Cleanup(func() {
				if proc.GroupLives(group) {
					_ = syscall.Kill(-group, syscall.SIGKILL) //nolint:errcheck // what a failed test leaves
				}
			})
			assert.Eventually(t, func() bool { return !proc.GroupLives(group) }, time.Second, 10*time.Millisecond, "the group outlives the kill")
		})
	}
}

// A program that runs on starts its next child when the kill ends one, so the kill stops the job first, and each group before the groups below it. The
// program writes its own id, then the id of each child. It ends by itself after 20 seconds.
func TestKillGroupID_EndsAJobThatStartsAChildAsSoonAsOneEnds(t *testing.T) {
	t.Parallel()

	const starts = `sub note { open my $f, ">>", $ARGV[0] or die; syswrite $f, "$$\n"; close $f }
note(); my $end = time + 20;
while (time < $end) {
my $child = fork;
if (!$child) { setpgrp 0, 0; note(); sleep 20; exit }
waitpid $child, 0 }`

	for _, c := range []struct{ name, job string }{
		{"the job itself", `exec perl -e "$2" "$1"`},
		{"a child that leads a group", `perl -e "setpgrp 0, 0; $2" "$1" & wait`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "ids")
			cmd := startJob(t, c.job, file, 2, starts)

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
			requireEnds(t, cmd)

			// The last child needs a moment to write its id.
			time.Sleep(100 * time.Millisecond)

			ids := idsIn(t, file)
			lives := func() bool { return slices.ContainsFunc(ids, proc.GroupLives) }
			t.Cleanup(func() {
				for _, id := range ids {
					if proc.GroupLives(id) {
						_ = syscall.Kill(-id, syscall.SIGKILL) //nolint:errcheck // what a failed test leaves
					}
				}
			})
			assert.Eventually(t, func() bool { return !lives() }, time.Second, 10*time.Millisecond, "a program or a child that it started during the kill lives on")
		})
	}
}

// A child of the job can join a group that another program leads. The kill must not reach that group.
func TestKillGroupID_LeavesAGroupThatNoChildOfTheJobLeads(t *testing.T) {
	t.Parallel()

	other := proc.GroupCommand(t.Context(), "sleep", []string{"60"}, t.TempDir())
	require.NoError(t, other.Start())
	t.Cleanup(func() {
		_ = other.Process.Kill() //nolint:errcheck // the test ends it
		_ = other.Wait()         //nolint:errcheck // a killed program ends with an error
	})

	file := filepath.Join(t.TempDir(), "ids")
	joins := `perl -e 'setpgrp 0, $ARGV[1] or die; open my $f, ">", $ARGV[0]; print $f "$$\n"; close $f; sleep 5' "$1" "$2" & wait`
	cmd := startJob(t, joins, file, 1, strconv.Itoa(other.Process.Pid))

	require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
	requireEnds(t, cmd)

	// A killed program that nothing waited for still takes a signal, so its state says whether it runs.
	state, err := exec.CommandContext(t.Context(), "ps", "-o", "stat=", "-p", strconv.Itoa(other.Process.Pid)).Output() //nolint:gosec // the id is an integer
	require.NoError(t, err)
	assert.NotContains(t, string(state), "Z", "the kill ended a program that is not of the job")
}

func TestKillGroupID_FailsWhenNoMemberIsLeft(t *testing.T) {
	t.Parallel()

	cmd := proc.GroupCommand(t.Context(), "true", nil, t.TempDir())
	require.NoError(t, cmd.Run())
	require.ErrorIs(t, proc.KillGroupID(cmd.Process.Pid), syscall.ESRCH)
}

// With no process table to read, the kill still ends the job, and says that it cannot tell what is left.
func TestKillGroupID_EndsTheJobWithNoProcessTable(t *testing.T) {
	cmd := proc.GroupCommand(t.Context(), "sleep", []string{"60"}, t.TempDir())
	require.NoError(t, cmd.Start())
	t.Setenv("PATH", t.TempDir())

	requireClean(t, false, proc.KillGroupID(cmd.Process.Pid))
	requireEnds(t, cmd)
	assert.False(t, proc.GroupLives(cmd.Process.Pid))
}
