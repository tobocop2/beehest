package ssh_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host/ssh"
)

const (
	// holderPID is the pid that the planned lock table gives to the holder of a slot.
	holderPID = 4242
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

// slotRow is one input of the read script: what the kernel lists, what the holder shows, and which tools answer for the host.
type slotRow struct {
	// locks is the planned text of /proc/locks. KEY1 and KEY2 stand for the keys of the two slot files.
	locks string
	// holder is the planned /proc entry of the holder. Nil means the host has no /proc entry for it.
	holder *plannedHolder
	// findmnt and stat are the bodies of fake tools. An empty body keeps the real tool.
	findmnt, stat string
	// missingLocks makes /proc/locks unreadable.
	missingLocks bool
	// held is the slot numbers that must read as held. wantErr is the text that the error of the read holds.
	held    []int
	wantErr string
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

// planProc writes the /proc entry of the holder under the folder.
func planProc(t *testing.T, folder string, holder *plannedHolder, replace func(string) string) {
	t.Helper()

	pid := filepath.Join(folder, strconv.Itoa(holderPID))
	require.NoError(t, os.MkdirAll(filepath.Join(pid, "fd"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(pid, "fdinfo"), 0o750))

	for number, target := range holder.opens {
		require.NoError(t, os.Symlink(target, filepath.Join(pid, "fd", number)))
	}

	for number, text := range holder.info {
		require.NoError(t, os.WriteFile(filepath.Join(pid, "fdinfo", number), []byte(replace(text)), 0o600))
	}
}

func TestReadLoad_TheHeldSlotsOfEveryPlannedKernelAndHost(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	if _, err := exec.LookPath("findmnt"); err != nil {
		t.Skip("findmnt is not on PATH")
	}

	other := &plannedHolder{
		opens: map[string]string{"3": "OTHER"},
		info:  map[string]string{"3": "lock:\t1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n"},
	}
	flockOne := "1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n"

	rows := map[string]slotRow{
		"a_flock_with_the_key_of_slot_1_holds_slot_1_and_not_slot_2": {locks: flockOne, held: []int{1}},
		"a_foreign_lock_on_the_same_mount_with_another_inode_holds_no_slot": {
			locks: "1: FLOCK  ADVISORY  WRITE 4242 KEY19 0 EOF\n",
		},
		"a_lock_of_a_holder_whose_descriptors_open_another_file_is_not_the_slot": {locks: flockOne, holder: other},
		"a_lock_of_a_holder_that_opens_the_slot_file_stays_held": {
			locks: flockOne,
			holder: &plannedHolder{
				opens: map[string]string{"3": "SLOT1"},
				info:  map[string]string{"3": "lock:\t1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n"},
			},
			held: []int{1},
		},
		"a_holder_with_no_readable_descriptor_table_stays_held": {locks: flockOne, held: []int{1}},
		"a_line_that_the_lock_table_repeats_counts_once_and_a_second_holder_still_counts": {
			locks:  flockOne + flockOne + "3: FLOCK  ADVISORY  WRITE 4244 KEY1 0 EOF\n",
			holder: other,
			held:   []int{1},
		},
		"a_holder_with_two_locks_of_one_key_and_one_fdinfo_line_stays_held": {
			locks:  flockOne + "2: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n",
			holder: other,
			held:   []int{1},
		},
		"a_holder_whose_every_lock_of_the_key_shows_in_fdinfo_is_not_the_slot": {
			locks: flockOne + "2: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n",
			holder: &plannedHolder{
				opens: map[string]string{"3": "OTHER", "4": "OTHER"},
				info: map[string]string{
					"3": "lock:\t1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n",
					"4": "lock:\t2: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n",
				},
			},
		},
		"a_findmnt_that_fails_is_an_error_that_names_findmnt":          {locks: flockOne, findmnt: "exit 1", wantErr: "findmnt: exit 1"},
		"a_findmnt_that_is_missing_is_an_error_that_names_findmnt":     {locks: flockOne, findmnt: "echo 'findmnt: not found' >&2; exit 127", wantErr: "findmnt: exit 127"},
		"a_findmnt_with_no_output_is_an_error_that_names_findmnt":      {locks: flockOne, findmnt: "exit 0", wantErr: "findmnt: no MAJ:MIN"},
		"a_findmnt_with_garbage_is_an_error_that_names_findmnt":        {locks: flockOne, findmnt: "echo notadevice", wantErr: "findmnt: no MAJ:MIN"},
		"a_findmnt_with_a_padded_value_is_an_error_that_names_findmnt": {locks: flockOne, findmnt: "echo '  0:42'", wantErr: "findmnt: no MAJ:MIN"},
		"a_findmnt_device_that_no_mount_has_is_an_error":               {locks: flockOne, findmnt: "echo 99:99", wantErr: "findmnt: device 99:99 matches no mount"},
		"a_stat_that_fails_is_an_error_that_names_stat":                {locks: flockOne, stat: "exit 1", wantErr: "stat: exit 1"},
		"a_stat_with_no_output_is_an_error_that_names_stat":            {locks: flockOne, stat: "exit 0", wantErr: "stat: no number"},
		"a_lock_table_that_cannot_be_read_is_an_error_that_names_it":   {missingLocks: true, wantErr: "proc-locks: cannot be read"},
	}

	for name, row := range rows {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runRow(t, row)
		})
	}
}

// planRunner returns the runner that shows the host of the row: its lock table, its /proc entry of the holder and its fake tools.
func planRunner(t *testing.T, row slotRow, keys *strings.Replacer) localRunner {
	t.Helper()

	runner := localRunner{locks: filepath.Join(t.TempDir(), "locks"), proc: t.TempDir()}
	if !row.missingLocks {
		require.NoError(t, os.WriteFile(runner.locks, []byte(keys.Replace(row.locks)), 0o600))
	}

	if row.holder != nil {
		planned := plannedHolder{opens: map[string]string{}, info: row.holder.info}
		for number, target := range row.holder.opens {
			planned.opens[number] = keys.Replace(target)
		}

		planProc(t, runner.proc, &planned, keys.Replace)
	}

	runner.first = t.TempDir()

	if row.findmnt != "" {
		writeFake(t, runner.first, "findmnt", row.findmnt)
	}

	if row.stat != "" {
		writeFake(t, runner.first, "stat", row.stat)
	}

	return runner
}

// runRow reads the held slots of a root with two slot files on the host that the row plans, and checks the answer of the row.
func runRow(t *testing.T, row slotRow) {
	t.Helper()

	root := t.TempDir()
	class := filepath.Join(root, ".beehest", "slots", "default")
	require.NoError(t, os.MkdirAll(class, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(class, "1.lock"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(class, "2.lock"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "other.file"), nil, 0o600))

	keys := strings.NewReplacer(
		keyOne, slotKey(t, filepath.Join(class, "1.lock")),
		keyTwo, slotKey(t, filepath.Join(class, "2.lock")),
		"OTHER", filepath.Join(root, "other.file"),
		"SLOT1", filepath.Join(class, "1.lock"),
	)

	h, err := ssh.New("gates", configRoot(root), planRunner(t, row, keys))
	require.NoError(t, err)

	got, err := h.ReadLoad(t.Context())

	if row.wantErr != "" {
		require.ErrorContains(t, err, row.wantErr)

		return
	}

	require.NoError(t, err)

	var held []int
	for _, slot := range got.Held {
		held = append(held, slot.Lock)
	}

	slices.Sort(held)
	assert.Equal(t, row.held, held)
}
