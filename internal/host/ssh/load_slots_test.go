package ssh_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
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
}

// slotRow is one input of the read script. A real flock holds slot 1, so the probe decides that slot 1 is held; the row plans how the host names its holder.
type slotRow struct {
	// locks is the planned text of /proc/locks. KEY1 and KEY2 stand for the keys of the two slot files.
	locks string
	// holders maps a pid to its planned /proc entry. A pid with no entry has no /proc entry on the host.
	holders map[int]*plannedHolder
	// findmnt and stat are the bodies of fake tools. An empty body keeps the real tool.
	findmnt, stat string
	// missingLocks makes /proc/locks unreadable.
	missingLocks bool
	// wantPID is the pid that the held slot 1 must name, 0 for no named holder.
	wantPID int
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
	require.NoError(t, os.MkdirAll(filepath.Join(pid, "fd"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(pid, "fdinfo"), 0o750))

	for number, target := range holder.opens {
		require.NoError(t, os.Symlink(replace(target), filepath.Join(pid, "fd", number)))
	}

	for number, text := range holder.info {
		require.NoError(t, os.WriteFile(filepath.Join(pid, "fdinfo", number), []byte(replace(text)), 0o600))
	}
}

func TestReadLoad_AHeldSlotNamesItsHolderFromTheLockTableOrPidZero(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	requireFlock(t)

	if _, err := exec.LookPath("findmnt"); err != nil {
		t.Skip("findmnt is not on PATH")
	}

	other := &plannedHolder{
		opens: map[string]string{"3": "OTHER"},
		info:  map[string]string{"3": "lock:\t1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n"},
	}
	flockOne := "1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n"

	rows := map[string]slotRow{
		"a_line_with_the_key_of_slot_1_names_its_pid": {locks: flockOne, wantPID: 4242},

		"a_table_with_no_line_for_the_key_names_pid_0": {locks: "1: FLOCK  ADVISORY  WRITE 4242 KEY2 0 EOF\n"},

		"a_line_with_pid_0_names_pid_0": {locks: "1: FLOCK  ADVISORY  WRITE 0 KEY1 0 EOF\n"},

		"a_lock_table_that_cannot_be_read_names_pid_0": {missingLocks: true},

		"a_holder_whose_descriptors_open_another_file_is_not_named": {locks: flockOne, holders: map[int]*plannedHolder{4242: other}},

		"a_holder_that_opens_the_slot_file_is_named": {locks: flockOne, holders: map[int]*plannedHolder{4242: {opens: map[string]string{"3": "SLOT1"}, info: other.info}}, wantPID: 4242},

		"a_holder_whose_fdinfo_shows_no_lock_of_the_key_is_named": {locks: flockOne, holders: map[int]*plannedHolder{4242: {opens: other.opens, info: map[string]string{"3": "lock:\t1: FLOCK  ADVISORY  WRITE 4242 KEY2 0 EOF\n"}}}, wantPID: 4242},

		"the_first_holder_that_is_not_refuted_is_named": {locks: flockOne + "2: FLOCK  ADVISORY  WRITE 4243 KEY1 0 EOF\n", holders: map[int]*plannedHolder{4242: other}, wantPID: 4243},

		"a_findmnt_that_fails_names_pid_0": {locks: flockOne, findmnt: "exit 1"},

		"a_findmnt_that_is_missing_names_pid_0": {locks: flockOne, findmnt: "echo 'findmnt: not found' >&2; exit 127"},

		"a_findmnt_with_no_output_names_pid_0": {locks: flockOne, findmnt: "exit 0"},

		"a_findmnt_with_garbage_names_pid_0": {locks: flockOne, findmnt: "echo notadevice"},

		"a_findmnt_with_a_padded_value_names_pid_0": {locks: flockOne, findmnt: "echo '  0:42'"},

		"a_findmnt_with_a_third_part_names_pid_0": {locks: flockOne, findmnt: "echo 0:42:7"},

		"a_stat_that_fails_names_pid_0": {locks: flockOne, stat: "exit 1"},

		"a_stat_with_no_output_names_pid_0": {locks: flockOne, stat: "exit 0"},
	}

	for name, row := range rows {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := readRow(t, row)

			require.Len(t, got.Held, 1)
			assert.Equal(t, 1, got.Held[0].Lock)
			assert.Equal(t, row.wantPID, got.Held[0].PID)
		})
	}
}

func TestReadLoad_ASlotThatTheLockTableListsButNothingHoldsReadsAsFree(t *testing.T) {
	t.Parallel()

	requireFlock(t)

	if _, err := exec.LookPath("findmnt"); err != nil {
		t.Skip("findmnt is not on PATH")
	}

	got := readRow(t, slotRow{locks: "1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n2: FLOCK  ADVISORY  WRITE 4243 KEY2 0 EOF\n", wantPID: 4242})

	require.Len(t, got.Held, 1, "slot 2 has a line in the table and no holder")
	assert.Equal(t, 1, got.Held[0].Lock)
}

func TestReadLoad_ASlotFileThatCannotBeOpenedStopsTheReadWithAnErrorThatNamesFlock(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	requireFlock(t)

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

// readRow reads the held slots of a root with two slot files, holds slot 1 with a real flock, and returns the first read that lists it.
// The host of the row plans the lock table, the /proc entries and the fake tools.
func readRow(t *testing.T, row slotRow) model.HostLoad {
	t.Helper()

	root := t.TempDir()
	class := makeSlots(t, root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "other.file"), nil, 0o600))
	holdLock(t, filepath.Join(class, "1.lock"))

	keys := strings.NewReplacer(
		keyOne, slotKey(t, filepath.Join(class, "1.lock")),
		keyTwo, slotKey(t, filepath.Join(class, "2.lock")),
		"OTHER", filepath.Join(root, "other.file"),
		"SLOT1", filepath.Join(class, "1.lock"),
	)

	runner := localRunner{locks: filepath.Join(t.TempDir(), "locks"), proc: t.TempDir(), first: t.TempDir()}
	if !row.missingLocks {
		require.NoError(t, os.WriteFile(runner.locks, []byte(keys.Replace(row.locks)), 0o600))
	}

	for pid, holder := range row.holders {
		planProc(t, runner.proc, pid, holder, keys.Replace)
	}

	if row.findmnt != "" {
		writeFake(t, runner.first, "findmnt", row.findmnt)
	}

	if row.stat != "" {
		writeFake(t, runner.first, "stat", row.stat)
	}

	h, err := ssh.New("gates", configRoot(root), runner)
	require.NoError(t, err)

	var got model.HostLoad

	eventually(t, "the probe finds slot 1 held", func() bool {
		got, err = h.ReadLoad(t.Context())

		return err == nil && len(got.Held) > 0
	})

	return got
}
