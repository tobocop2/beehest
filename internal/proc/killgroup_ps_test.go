package proc_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

// The kill ends the job whatever ps prints: a line that is no process, no process at all, or a job that never stands still.
func TestKillGroupID_EndsTheJobWhateverPsPrints(t *testing.T) {
	for _, c := range []struct {
		name, script string
		least        time.Duration
	}{
		{"a line that is no process", "echo no process", 0},
		{"no process", "exit 0", 0},
		// The shell that ps runs in is a child of the test, so the id of the job comes from the file that the test writes.
		{"a job that never stands still", `read -r id < "${0%/*}/job"; echo "$id 1 $id R"`, 2 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := proc.GroupCommand(t.Context(), "sleep", []string{"60"}, t.TempDir())
			require.NoError(t, cmd.Start())

			dir := t.TempDir()
			writeID(t, filepath.Join(dir, "job"), cmd.Process.Pid)
			require.NoError(t, exectest.Write(filepath.Join(dir, "ps"), "#!/bin/sh\n"+c.script+"\n"))
			t.Setenv("PATH", dir)

			begin := time.Now()

			require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
			assert.GreaterOrEqual(t, time.Since(begin), c.least)
			require.Error(t, cmd.Wait())
			assert.False(t, proc.GroupLives(cmd.Process.Pid))
		})
	}
}

// The first look shows a dead child of the job that led a group. Then the number belongs to a program that is no child of the job, and the kill must leave it.
func TestKillGroupID_LeavesAProgramThatGotTheNumberOfADeadChild(t *testing.T) {
	other := proc.GroupCommand(t.Context(), "sleep", []string{"60"}, t.TempDir())
	require.NoError(t, other.Start())
	t.Cleanup(func() {
		_ = other.Process.Kill() //nolint:errcheck // the test ends it
		_ = other.Wait()         //nolint:errcheck // a killed program ends with an error
	})

	cmd := proc.GroupCommand(t.Context(), "sleep", []string{"60"}, t.TempDir())
	require.NoError(t, cmd.Start())

	dir := t.TempDir()
	writeID(t, filepath.Join(dir, "job"), cmd.Process.Pid)
	writeID(t, filepath.Join(dir, "other"), other.Process.Pid)

	script := `#!/bin/sh
d=${0%/*}; read -r job < "$d/job"; read -r other < "$d/other"
echo "$job 1 $job T"
if [ -e "$d/looked" ]; then echo "$other 1 $other S"; else echo "$other $job $other Z"; : > "$d/looked"; fi
`
	require.NoError(t, exectest.Write(filepath.Join(dir, "ps"), script))

	ps, err := exec.LookPath("ps")
	require.NoError(t, err)
	t.Setenv("PATH", dir)
	require.NoError(t, proc.KillGroupID(cmd.Process.Pid))
	require.Error(t, cmd.Wait())
	require.FileExists(t, filepath.Join(dir, "looked"))

	state, err := exec.CommandContext(t.Context(), ps, "-o", "stat=", "-p", strconv.Itoa(other.Process.Pid)).Output() //nolint:gosec // the id is an integer
	require.NoError(t, err)
	assert.NotContains(t, string(state), "Z", "the kill ended a program that is not of the job")
}

// writeID writes a process id and a line end to the file.
func writeID(t *testing.T, file string, id int) {
	t.Helper()

	require.NoError(t, os.WriteFile(file, []byte(strconv.Itoa(id)+"\n"), 0o600))
}
