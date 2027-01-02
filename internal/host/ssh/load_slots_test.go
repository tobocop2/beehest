package ssh_test

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// keyOne and keyTwo stand for the lock keys of slot 1 and slot 2 in a planned text.
	keyOne = "KEY1"
	keyTwo = "KEY2"
)

// plannedHolder is the /proc entry of a holder: the files its descriptors open, and the fdinfo text of each descriptor.
type plannedHolder struct {
	// opens maps a descriptor number to the file that the descriptor opens, as a path under the root of the test.
	opens map[string]string
	// info maps a descriptor number to its fdinfo text.
	info map[string]string
	// ticks, when set, is the start time of the process in its stat file, in clock ticks after the boot.
	ticks string
	// hidden makes the entry one of another user: its descriptors cannot be read.
	hidden bool
	// boot is the btime line of /proc/stat, the second of the boot on the wall clock. It moves when the clock steps. Empty is 1000000000.
	boot string
}

// rowKind is how a row of the read contract gets its answer.
type rowKind int

const (
	// kindScript runs the real read script in a real shell. A real flock holds slot 1, so the probe decides that slot 1 is held; the row plans how the host names its holder.
	kindScript rowKind = iota
	// kindCanned gives the reader a fixed host text through the fake machine.
	kindCanned
	// kindHang gives the reader a link that never answers.
	kindHang
)

// slotRow is one input of the read contract and the outcome that the reader and the verdict must give for it.
type slotRow struct {
	kind rowKind
	// locks is the planned text of /proc/locks. KEY1 and KEY2 stand for the keys of the two slot files.
	locks string
	// holders maps a pid to its planned /proc entry. A pid with no entry has no /proc entry on the host.
	holders map[int]*plannedHolder
	// cgroups maps a pid to the planned text of its /proc/<pid>/cgroup.
	cgroups map[int]string
	// findmnt and stat are the bodies of fake tools. An empty body keeps the real tool.
	findmnt, stat string
	// took is the text of the lock file of slot 1, which holds the uptime at the take. Empty leaves the file empty.
	took string
	// missingLocks makes /proc/locks unreadable.
	missingLocks bool
	// realKernel reads the lock table of the machine, with no planned table, entry or tool. The named holder is then any pid above 0.
	realKernel bool
	// waiting plants one waiting file in the folder of the slots.
	waiting bool
	// answer is the host text of a canned row.
	answer string
	// deadline is the caller deadline of a hang row, and readTimeout its read timeout. Zero keeps the default.
	deadline, readTimeout time.Duration
	// wantPID is the pid that the held slot 1 of a script row must name, 0 for no named holder.
	wantPID int
	// wantUnit is the unit of that holder, empty for none.
	wantUnit string
	// wantWaiting is the waiting count of a script row.
	wantWaiting int
	// wantFigures asks for the figures that a real folder reports: cores and a readable disk.
	wantFigures bool
	// wantHeld is the whole list of held slots of a canned row.
	wantHeld []model.SlotHolder
	// wantErr is the pattern that the error text of a failed read must match.
	wantErr string
	// wantWaitLeast and wantWaitMost are the range in milliseconds of the wait that the error names. A most of 0 sets no range.
	wantWaitLeast, wantWaitMost int
	// wantVerdict is the verdict word of the host for this reading, or empty when the row states none.
	wantVerdict host.VerdictWord
}

// slotKey returns the text that /proc/locks prints for a slot file: the device of its mount and its inode.
func slotKey(t *testing.T, file string) string {
	t.Helper()

	// The command line is fixed and the folder of the file is the working folder, so the call holds no value of the test.
	cmd := exec.CommandContext(t.Context(), "findmnt", "-nr", "-o", "MAJ:MIN", "-T", ".")
	cmd.Dir = filepath.Dir(file)
	out, err := cmd.Output()
	require.NoError(t, err)

	major, minor, found := strings.Cut(strings.TrimSpace(string(out)), ":")
	require.True(t, found)

	majorNumber, err := strconv.Atoi(major)
	require.NoError(t, err)

	minorNumber, err := strconv.Atoi(minor)
	require.NoError(t, err)

	return fmt.Sprintf("%02x:%02x:%d", majorNumber, minorNumber, statOf(t, file).Ino)
}

// writeFake writes a fake tool into the folder and returns the folder.
func writeFake(t *testing.T, folder, name, body string) string {
	t.Helper()

	require.NoError(t, exectest.Write(filepath.Join(folder, name), "#!/bin/sh\n"+body+"\n"))

	return folder
}

// planProc writes the /proc entry of a holder under the folder.
func planProc(t *testing.T, folder string, pidNumber int, holder *plannedHolder, replace func(string) string) {
	t.Helper()

	pid := filepath.Join(folder, strconv.Itoa(pidNumber))
	if holder.ticks != "" {
		require.NoError(t, os.MkdirAll(pid, 0o750))
		// The name of a program can hold a space and a ")", so the fields are counted from the last ")".
		stat := fmt.Sprintf("%d (a ) b) S%s %s 0\n", pidNumber, strings.Repeat(" 0", 18), holder.ticks)
		require.NoError(t, os.WriteFile(filepath.Join(pid, "stat"), []byte(stat), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(folder, "stat"), []byte("cpu 1\nbtime "+cmp.Or(holder.boot, "1000000000")+"\n"), 0o600))
	}

	if holder.hidden {
		return
	}

	require.NoError(t, os.MkdirAll(filepath.Join(pid, "fd"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(pid, "fdinfo"), 0o750))

	for number, target := range holder.opens {
		require.NoError(t, os.Symlink(replace(target), filepath.Join(pid, "fd", number)))
	}

	for number, text := range holder.info {
		require.NoError(t, os.WriteFile(filepath.Join(pid, "fdinfo", number), []byte(replace(text)), 0o600))
	}
}

func TestReadLoad_ASlotFileThatCannotBeOpenedStopsTheReadWithAnErrorThatNamesFlock(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	exectest.RequireFlock(t)

	if os.Geteuid() == 0 {
		t.Skip("root opens a file with no permission")
	}

	root := t.TempDir()
	class := makeSlots(t, root)
	require.NoError(t, os.Chmod(filepath.Join(class, "2.lock"), 0o000))

	h, err := ssh.New("gates", configRoot(root), localRunner{})
	require.NoError(t, err)

	_, err = h.ReadLoad(t.Context())

	require.ErrorContains(t, err, "flock: exit")
}
