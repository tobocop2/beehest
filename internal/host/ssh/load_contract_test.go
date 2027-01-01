package ssh_test

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

// flockOne is the line of the lock table that names pid 4242 as the holder of slot 1.
const flockOne = "1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n"

// shiftedFindmnt is the body of a fake findmnt that asks the real one and adds a major and a minor to its answer. The device is valid and never the real one.
// The fake sits first on PATH, so the real tool is the first word of PATH without its first folder.
const shiftedFindmnt = `out=$(PATH=${PATH#*:} findmnt "$@") || exit 1; echo "$out" | awk -F: -v a=%d -v b=%d '{ print $1 + a ":" $2 + b }'`

// cannedPIDRows are the rows of a holder pid that the kernel does not name. The slot is held with pid 0 and the next slot reads as usual.
func cannedPIDRows() map[string]slotRow {
	rows := map[string]slotRow{}

	for name, pid := range map[string]string{"zero": "0", "negative": "-1", "not_a_number": "abc", "overflow": "99999999999999999999"} {
		row := slotRow{kind: kindCanned, wantVerdict: host.VerdictBusy}
		row.answer = loadHead + "beehest-held default 1 " + pid + "\nbeehest-held default 2 4243\nbeehest-df\n" + hosttest.DFBoth
		row.wantHeld = []model.SlotHolder{{Class: model.DefaultClass, Lock: 1}, {Class: model.DefaultClass, Lock: 2, PID: 4243}}

		rows["a_held_slot_with_a_pid_that_is_"+name+"_names_pid_0"] = row
	}

	return rows
}

// hangRows are the rows of a link that never answers: the error names the shorter of the caller deadline and the read timeout, and the verdict is unreadable.
func hangRows() map[string]slotRow {
	const noAnswer = `^no answer in \d+ms$`

	hang := slotRow{kind: kindHang, wantVerdict: host.VerdictUnreadable}

	never := hang
	never.readTimeout = 100 * time.Millisecond
	never.wantErr = "^no answer in 100ms$"

	atGrain := hang
	atGrain.deadline = 300 * time.Millisecond
	atGrain.wantErr = noAnswer
	atGrain.wantWaitLeast = 250
	atGrain.wantWaitMost = 300

	underGrain := hang
	underGrain.deadline = 40 * time.Millisecond
	underGrain.wantErr = noAnswer
	underGrain.wantWaitLeast = 1
	underGrain.wantWaitMost = 40

	longer := never
	longer.deadline = time.Hour

	return map[string]slotRow{
		"a_link_that_never_answers_ends_as_no_answer_within_the_timeout": never,

		"a_caller_deadline_at_the_grain_or_above_is_the_wait_the_error_names": atGrain,

		"a_caller_deadline_under_the_grain_is_the_wait_the_error_names": underGrain,

		"a_caller_deadline_over_the_timeout_leaves_the_timeout_as_the_wait": longer,
	}
}

// splitTableRows are the sixteen subsets of a lock table of four lines. Slot 1 is held by a real flock, so each reads as held, and the pid is 4242 only when the line of slot 1 is in the subset.
func splitTableRows() map[string]slotRow {
	lines := []string{
		flockOne,
		"2: FLOCK  ADVISORY  WRITE 4243 KEY2 0 EOF\n",
		"3: POSIX  ADVISORY  WRITE 4244 KEY1 0 EOF\n",
		"4: FLOCK  ADVISORY  READ  4245 99:99:1 0 EOF\n",
	}
	rows := map[string]slotRow{}

	for mask := range 1 << len(lines) {
		var table strings.Builder

		for i, line := range lines {
			if mask&(1<<i) != 0 {
				table.WriteString(line)
			}
		}

		row := slotRow{locks: table.String(), wantVerdict: host.VerdictBusy}
		if mask&1 != 0 {
			row.wantPID = 4242
		}

		rows[fmt.Sprintf("a_split_table_of_the_lines_%04b_still_finds_the_held_slot", mask)] = row
	}

	return rows
}

// deviceRows are the rows of a findmnt that prints a valid device unlike the one of the kernel. The slot is held and the holder is not named.
func deviceRows() map[string]slotRow {
	rows := map[string]slotRow{}

	for name, shift := range map[string][2]int{"major_plus_1": {1, 0}, "minor_plus_1": {0, 1}, "both_plus_100": {100, 100}} {
		rows["a_findmnt_with_a_valid_device_of_"+name+"_names_pid_0"] = slotRow{locks: flockOne, findmnt: fmt.Sprintf(shiftedFindmnt, shift[0], shift[1])}
	}

	return rows
}

// cgroupRows are the rows of the unit of a holder, read from its cgroup file.
func cgroupRows() map[string]slotRow {
	// The planned entry shows no descriptor, so the holder is named only with the time of its take in the lock file.
	holder := func(cgroup string) slotRow {
		return slotRow{locks: flockOne, took: "500.00\n", cgroups: map[int]string{4242: cgroup}, wantPID: 4242}
	}

	job := holder("0::/user.slice/user-1000.slice/user@1000.service/app.slice/beehest-rvprobe1.service\n")
	job.wantUnit = "beehest-rvprobe1"

	return map[string]slotRow{
		"a_holder_in_a_job_unit_names_the_unit": job,

		"a_holder_in_a_login_session_has_no_unit": holder("0::/user.slice/user-1000.slice/session-3.scope\n"),

		"a_holder_with_no_cgroup_file_has_no_unit": {locks: flockOne, wantPID: 4242},
	}
}

// holderRows are the rows of the lock table and the /proc entries that name the holder of slot 1.
func holderRows() map[string]slotRow {
	other := &plannedHolder{
		opens: map[string]string{"3": "OTHER"},
		info:  map[string]string{"3": "lock:\t1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n"},
	}

	// A waiting job opens the slot file for each try, and takes no lock.
	opener := &plannedHolder{opens: map[string]string{"3": "SLOT1"}, info: map[string]string{"3": "pos:\t0\n"}}
	locker := &plannedHolder{opens: map[string]string{"3": "SLOT1"}, info: map[string]string{"3": "pos:\t0\nlock:\t1: FLOCK  ADVISORY  WRITE 4242 KEY1 0 EOF\n"}}
	both := map[int]string{1000: "0::/app.slice/beehest-waiter.service\n", 5000: "0::/app.slice/beehest-holder.service\n"}

	return map[string]slotRow{
		"a_job_that_only_has_the_slot_file_open_is_not_named": {locks: flockOne, holders: map[int]*plannedHolder{1000: opener}, cgroups: map[int]string{1000: both[1000]}, wantPID: 4242},

		"the_job_with_the_lock_is_named_and_not_one_that_only_has_the_file_open": {locks: flockOne, holders: map[int]*plannedHolder{1000: opener, 5000: locker}, cgroups: both, wantPID: 5000, wantUnit: "beehest-holder"},

		"a_line_with_the_key_of_slot_1_names_its_pid": {locks: flockOne, wantPID: 4242, wantVerdict: host.VerdictBusy},

		"a_table_with_no_line_for_the_key_names_pid_0": {locks: "1: FLOCK  ADVISORY  WRITE 4242 KEY2 0 EOF\n", wantVerdict: host.VerdictBusy},

		"a_line_with_pid_0_names_pid_0": {locks: "1: FLOCK  ADVISORY  WRITE 0 KEY1 0 EOF\n"},

		"a_lock_table_that_cannot_be_read_names_pid_0": {missingLocks: true},

		"a_line_for_a_free_slot_reads_free": {locks: flockOne + "2: FLOCK  ADVISORY  WRITE 4243 KEY2 0 EOF\n", wantPID: 4242},

		"a_holder_whose_descriptors_open_another_file_is_not_named": {locks: flockOne, holders: map[int]*plannedHolder{4242: other}},

		"a_holder_that_opens_the_slot_file_is_named": {locks: flockOne, holders: map[int]*plannedHolder{4242: {opens: map[string]string{"3": "SLOT1"}, info: other.info}}, wantPID: 4242},

		// The take was 500 seconds after the boot. A tick is a hundredth of a second.
		"a_program_of_another_user_that_started_after_the_take_is_not_named":                {locks: flockOne, took: "500.00\n", holders: map[int]*plannedHolder{4242: {hidden: true, ticks: "900000000000"}}},
		"a_holder_of_another_user_that_started_before_the_take_is_named":                    {locks: flockOne, took: "500.00\n", holders: map[int]*plannedHolder{4242: {hidden: true, ticks: "100"}}, wantPID: 4242},
		"a_holder_is_named_after_the_host_clock_steps_forward":                              {locks: flockOne, took: "500.00\n", holders: map[int]*plannedHolder{4242: {hidden: true, ticks: "100", boot: "9000000000"}}, wantPID: 4242},
		"a_program_that_started_within_a_second_of_the_take_is_named":                       {locks: flockOne, took: "500.00\n", holders: map[int]*plannedHolder{4242: {hidden: true, ticks: "50100"}}, wantPID: 4242},
		"a_program_that_started_two_seconds_after_the_take_is_not_named":                    {locks: flockOne, took: "500.00\n", holders: map[int]*plannedHolder{4242: {hidden: true, ticks: "50200"}}},
		// A job of an older build empties the lock file, and so does a take whose write fails on a full disk.
		"a_lock_file_with_no_time_of_a_take_names_no_hidden_holder":                         {locks: flockOne, holders: map[int]*plannedHolder{4242: {hidden: true, ticks: "900000000000"}}},
		"a_lock_file_with_no_time_of_a_take_names_a_holder_whose_descriptor_has_the_lock":   {locks: flockOne, holders: map[int]*plannedHolder{4242: {opens: map[string]string{"3": "SLOT1"}, info: other.info}}, wantPID: 4242},
		"a_lock_file_with_no_time_of_a_take_names_no_program_that_only_opens_the_slot_file": {locks: flockOne, holders: map[int]*plannedHolder{4242: {opens: map[string]string{"3": "SLOT1"}, info: map[string]string{"3": "pos:\t0\n"}}}},
		"a_program_with_the_number_of_an_ended_holder_is_not_named":                         {locks: flockOne, holders: map[int]*plannedHolder{4242: {opens: other.opens, info: map[string]string{"3": "pos:\t0\n"}}}},

		"the_first_holder_that_is_not_refuted_is_named": {locks: flockOne + "2: FLOCK  ADVISORY  WRITE 4243 KEY1 0 EOF\n", holders: map[int]*plannedHolder{4242: other}, wantPID: 4243},

		"a_findmnt_that_fails_names_pid_0": {locks: flockOne, findmnt: "exit 1"},

		"a_findmnt_that_is_missing_names_pid_0": {locks: flockOne, findmnt: "echo 'findmnt: not found' >&2; exit 127"},

		"a_findmnt_with_no_output_names_pid_0": {locks: flockOne, findmnt: "exit 0"},

		"a_findmnt_with_garbage_names_pid_0": {locks: flockOne, findmnt: "echo notadevice"},

		"a_findmnt_with_a_padded_value_names_pid_0": {locks: flockOne, findmnt: "echo '  0:42'"},

		"a_findmnt_with_a_third_part_names_pid_0": {locks: flockOne, findmnt: "echo 0:42:7"},

		"a_stat_that_fails_names_pid_0": {locks: flockOne, stat: "exit 1"},

		"a_stat_with_no_output_names_pid_0": {locks: flockOne, stat: "exit 0"},

		"the_lock_table_of_the_kernel_names_a_holder_and_a_real_folder_reports_its_figures": {realKernel: true, waiting: true, wantWaiting: 1, wantFigures: true, wantVerdict: host.VerdictBusy},
	}
}

// contractRows is every row of the contract of the read of an ssh host.
func contractRows() map[string]slotRow {
	rows := map[string]slotRow{}

	for _, group := range []map[string]slotRow{holderRows(), cgroupRows(), splitTableRows(), deviceRows(), cannedPIDRows(), hangRows()} {
		maps.Copy(rows, group)
	}

	return rows
}

func TestReadLoad_EachRowOfTheContractGivesItsHeldSlotsItsErrorAndItsVerdict(t *testing.T) {
	t.Parallel()

	for name, row := range contractRows() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := readContractRow(t, row)

			if row.wantErr != "" {
				require.ErrorIs(t, err, ssh.ErrNoAnswer)
				assertWait(t, row, err)
			} else {
				require.NoError(t, err)
				assertHeld(t, row, got)
			}

			assertVerdict(t, row, got, err)
		})
	}
}

// readContractRow reads the host of the row with the reader and returns the reading and the error of the read.
func readContractRow(t *testing.T, row slotRow) (model.HostLoad, error) {
	t.Helper()

	switch row.kind {
	case kindCanned:
		return readAnswer(t, row.answer)
	case kindHang:
		return readHang(t, row)
	case kindScript:
		return readRow(t, row), nil
	}

	t.Fatalf("the row has the unknown kind %d", row.kind)

	return model.HostLoad{}, nil
}

// readHang reads a host whose link never answers, with the caller deadline and the read timeout of the row. The read must end within three seconds.
func readHang(t *testing.T, row slotRow) (model.HostLoad, error) {
	t.Helper()

	var options []ssh.Option
	if row.readTimeout > 0 {
		options = append(options, ssh.WithReadTimeout(row.readTimeout))
	}

	h, err := ssh.New("gates", config(), hangingRunner{machine: sshtest.New(hosttest.Working)}, options...)
	require.NoError(t, err)

	ctx := t.Context()

	if row.deadline > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, row.deadline)
		defer cancel()
	}

	start := time.Now()
	got, err := h.ReadLoad(ctx)

	assert.Less(t, time.Since(start), 3*time.Second)

	return got, err
}

// assertWait checks that the error text of a no-answer read matches the pattern of the row, and that the wait it names is in the range of the row.
func assertWait(t *testing.T, row slotRow, err error) {
	t.Helper()

	assert.Regexp(t, row.wantErr, err.Error())

	if row.wantWaitMost == 0 {
		return
	}

	wait, perr := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(err.Error(), "no answer in "), "ms"))
	require.NoError(t, perr)
	assert.GreaterOrEqual(t, wait, row.wantWaitLeast)
	assert.LessOrEqual(t, wait, row.wantWaitMost)
}

// assertHeld checks the held slots of a reading: the whole list of a canned row, and for a script row slot 1 with its holder, its unit and the figures of the row. Slot 2 is free.
func assertHeld(t *testing.T, row slotRow, got model.HostLoad) {
	t.Helper()

	if row.kind == kindCanned {
		assert.Equal(t, row.wantHeld, got.Held)

		return
	}

	require.Len(t, got.Held, 1, "slot 1 is held and slot 2 is free")
	assert.Equal(t, model.DefaultClass, got.Held[0].Class)
	assert.Equal(t, 1, got.Held[0].Lock)
	assert.Equal(t, row.wantWaiting, got.Waiting)

	if row.realKernel {
		assert.Positive(t, got.Held[0].PID, "the kernel lists the lock of the holder")
	} else {
		assert.Equal(t, row.wantPID, got.Held[0].PID)
		assert.Equal(t, row.wantUnit, got.Held[0].Unit)
	}

	if row.wantFigures {
		assert.Positive(t, got.Cores)
		assert.True(t, got.Disk.Readable)
	}
}

// assertVerdict checks the verdict of a host that is up, with the held slots of the reading, a cap of one slot of the default class and an idle machine. A row with no verdict word states none.
func assertVerdict(t *testing.T, row slotRow, got model.HostLoad, err error) {
	t.Helper()

	if row.wantVerdict == "" {
		return
	}

	in := host.VerdictInput{
		Unreadable: err != nil,
		State:      model.HostUp,
		Load:       model.HostLoad{Cores: 4, Held: got.Held},
		Caps:       map[string]int{model.DefaultClass: 1},
	}

	assert.Equal(t, row.wantVerdict, host.Verdict(in))
}

// readRow reads the held slots of a root with two slot files, holds slot 1 with a real flock, and returns the first read that lists it.
// The host of the row plans the lock table, the /proc entries and the fake tools.
func readRow(t *testing.T, row slotRow) model.HostLoad {
	t.Helper()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	requireFlock(t)

	if _, err := exec.LookPath("findmnt"); err != nil {
		t.Skip("findmnt is not on PATH")
	}

	root := t.TempDir()
	class := makeSlots(t, root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "other.file"), nil, 0o600))

	if row.waiting {
		require.NoError(t, os.WriteFile(filepath.Join(root, ".beehest", "beehest-w1.waiting"), nil, 0o600))
	}

	holdLock(t, filepath.Join(class, "1.lock"))

	if row.took != "" {
		require.NoError(t, os.WriteFile(filepath.Join(class, "1.lock"), []byte(row.took), 0o600))
	}

	runner := localRunner{}
	if !row.realKernel {
		runner = plannedRunner(t, row, strings.NewReplacer(
			keyOne, slotKey(t, filepath.Join(class, "1.lock")),
			keyTwo, slotKey(t, filepath.Join(class, "2.lock")),
			"OTHER", filepath.Join(root, "other.file"),
			"SLOT1", filepath.Join(class, "1.lock"),
		))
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

// plannedRunner returns a runner whose host has the lock table, the /proc entries, the cgroup files and the fake tools that the row plans. The keys replace the names of the files in the planned text.
func plannedRunner(t *testing.T, row slotRow, keys *strings.Replacer) localRunner {
	t.Helper()

	runner := localRunner{locks: filepath.Join(t.TempDir(), "locks"), proc: t.TempDir(), first: t.TempDir()}
	if !row.missingLocks {
		require.NoError(t, os.WriteFile(runner.locks, []byte(keys.Replace(row.locks)), 0o600))
	}

	for pid, holder := range row.holders {
		planProc(t, runner.proc, pid, holder, keys.Replace)
	}

	for pid, text := range row.cgroups {
		pidDir := filepath.Join(runner.proc, strconv.Itoa(pid))
		require.NoError(t, os.MkdirAll(pidDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(pidDir, "cgroup"), []byte(text), 0o600))
	}

	if row.findmnt != "" {
		writeFake(t, runner.first, "findmnt", row.findmnt)
	}

	if row.stat != "" {
		writeFake(t, runner.first, "stat", row.stat)
	}

	return runner
}
