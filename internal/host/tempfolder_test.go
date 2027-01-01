package host_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

const (
	dfHead = "Filesystem 1024-blocks Used Available Capacity Mounted on\n"
	dfWork = "/dev/a 104857600 10485760 94371840 10% /home\n"
	dfTemp = "tmpfs 2097152 2097100 52 100% /tmp\n"
)

func TestParseDisk_ATemporaryFolderOnAnotherFileSystemHasItsOwnReading(t *testing.T) {
	t.Parallel()

	got, err := host.ParseDisk(dfHead + dfWork + dfTemp)

	require.NoError(t, err)
	assert.Equal(t, model.DiskReading{FreeBytes: 94371840 * 1024, Readable: true, TempFolder: "/tmp", TempFreeBytes: 52 * 1024}, got)
}

func TestParseDisk_ATemporaryFolderOnTheSameFileSystemAddsNothing(t *testing.T) {
	t.Parallel()

	got, err := host.ParseDisk(dfHead + dfWork + dfWork)

	require.NoError(t, err)
	assert.Equal(t, model.DiskReading{FreeBytes: 94371840 * 1024, Readable: true}, got)
}

func TestParseDisk_RefusesAnAnswerThatDoesNotHoldBothFolders(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]string{
		"nothing":         "",
		"one folder":      dfHead + dfWork,
		"a bad work line": dfHead + "x\n" + dfTemp,
		"a bad temp line": dfHead + dfWork + "x\n",
		"a fourth line":   dfHead + dfWork + dfTemp + dfTemp,
	} {
		got, err := host.ParseDisk(answer)

		require.ErrorIs(t, err, host.ErrDiskText, name)
		assert.Equal(t, model.DiskReading{}, got, name)
	}
}

func TestDiskScript_ReadsTheFolderOfItsArgumentAndTheTemporaryFolderOnThisMachine(t *testing.T) {
	t.Parallel()

	out := proc.NewExecRunner("sh", "").Run(t.Context(), []string{"-c", host.DiskScript, "sh", t.TempDir()})
	require.Zero(t, out.ExitCode, out.Stderr)

	got, err := host.ParseDisk(out.Stdout)

	require.NoError(t, err, out.Stdout)
	assert.True(t, got.Readable)
}

func TestDiskScript_GivesDFTheFolderOfItsArgumentAndThenTheOneOfTMPDIR(t *testing.T) {
	t.Parallel()

	// A stand-in for df prints its arguments, so no file system of this machine counts.
	script := `df() { printf '%s\n' "$@"; }; TMPDIR=/stand/temp; ` + host.DiskScript

	out := proc.NewExecRunner("sh", "").Run(t.Context(), []string{"-c", script, "sh", "/stand/work"})

	require.Zero(t, out.ExitCode, out.Stderr)
	assert.Equal(t, "-P\n-k\n/stand/work\n/stand/temp\n-P\n-i\n/stand/work\n/stand/temp\n", out.Stdout)
}

func tempReading(workGB, tempGB uint64) model.HostStatus {
	return model.HostStatus{State: model.HostUp, Disk: model.DiskReading{FreeBytes: workGB * gb, Readable: true, TempFolder: "/tmp", TempFreeBytes: tempGB * gb}}
}

func TestDiskFloor_RefusesATemporaryFolderUnderTheFloorAndNamesItsFileSystem(t *testing.T) {
	t.Parallel()

	err := host.DiskFloor(t.Context(), &stubHost{status: tempReading(900, 3)}, 50)

	require.ErrorIs(t, err, host.ErrDiskLow)
	require.ErrorContains(t, err, "3 GB free on the file system /tmp of the temporary folder, floor 50 GB")

	require.NoError(t, host.DiskFloor(t.Context(), &stubHost{status: tempReading(900, 50)}, 50), "exactly the floor")
	require.ErrorContains(t, host.DiskFloor(t.Context(), &stubHost{status: tempReading(3, 900)}, 50), "3 GB free, floor 50 GB", "the work folder keeps its text")
}

// tempDuring runs one job that ends in state on a host whose reading is after when the job ends, and gives the state that the guard reports.
func tempDuring(t *testing.T, state model.JobState, after model.HostStatus, statusErr error) model.JobState {
	t.Helper()

	d := newDiskHost(60 * gb)
	d.addJob("1")

	ended := startWait(t, d, newGuard(d), "1")

	d.mu.Lock()
	d.after, d.statusErr = &after, statusErr
	d.jobs["1"] <- state
	d.mu.Unlock()

	got := <-ended
	require.NoError(t, got.err)
	assert.Empty(t, d.cancels())

	return got.state
}

func TestDiskWatch_AJobThatFailedOnAFullTemporaryFolderIsAProblemOfTheHost(t *testing.T) {
	t.Parallel()

	assert.Equal(t, model.JobDiskFull, tempDuring(t, model.JobFailed, tempReading(900, 0), nil))
	assert.Equal(t, model.JobDiskFull, tempDuring(t, model.JobFailed, tempReading(3, 0), nil), "both file systems are low")
	assert.Equal(t, model.JobSucceeded, tempDuring(t, model.JobSucceeded, tempReading(900, 0), nil), "a job that passed stays passed")
	assert.Equal(t, model.JobFailed, tempDuring(t, model.JobFailed, tempReading(900, 60), nil), "a temporary folder with room")
	assert.Equal(t, model.JobFailed, tempDuring(t, model.JobFailed, model.HostStatus{Disk: model.DiskReading{FreeBytes: 900 * gb, Readable: true}}, nil), "one file system")
	assert.Equal(t, model.JobFailed, tempDuring(t, model.JobFailed, tempReading(900, 0), errDown), "a host that cannot be read")
}

func TestHostStatus_AFullTemporaryFolderNamesItsFileSystemAndItsFreeSpace(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		workGB, tempGB uint64
		folder         string
		free           *uint64
	}{
		"the temporary folder alone is low": {900, 3, "/tmp", new(uint64(3) * gb)},
		"the work folder alone is low":      {3, 900, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			load := reading(0.1, 0)
			load.Disk = tempReading(tc.workGB, tc.tempGB).Disk
			one := declared("h", &fakeReader{status: model.HostStatus{State: model.HostUp}, load: load})
			one.FloorGB = 50

			got := readOne(t, one)

			require.NotNil(t, got.DiskLow)
			assert.Equal(t, host.DiskLow{FloorGB: 50, TempFolder: tc.folder, TempFreeBytes: tc.free}, *got.DiskLow)
		})
	}
}

// unitRead runs host.UnitDiskScript with shell stand-ins for df and systemctl. df prints its arguments, so no file system of this machine counts.
// shellTemp is the TMPDIR of the shell of the read, and manager is the systemctl stand-in.
func unitRead(t *testing.T, shellTemp, manager string) (string, string) {
	t.Helper()

	script := `df() { printf '%s\n' "$@"; }; systemctl() { ` + manager + `; }; TMPDIR=` + model.ShellQuote(shellTemp) + "; " + host.UnitDiskScript
	out := proc.NewExecRunner("sh", "").Run(t.Context(), []string{"-c", script, "sh", "/stand/work"})
	require.Zero(t, out.ExitCode, out.Stderr)

	return out.Stdout, out.Stderr
}

// managerSays is a systemctl stand-in whose environment holds the lines.
func managerSays(lines ...string) string {
	quoted := make([]string, len(lines))
	for i, line := range lines {
		quoted[i] = model.ShellQuote(line)
	}

	return `test "$*" = "--user show-environment" && printf '%s\n' ` + strings.Join(quoted, " ")
}

func TestUnitDiskScript_GivesDFTheTMPDIRThatAJobGets(t *testing.T) {
	t.Parallel()

	shell, unit := t.TempDir(), t.TempDir()
	spaced := filepath.Join(t.TempDir(), "a folder")
	require.NoError(t, os.Mkdir(spaced, 0o700))

	odd := filepath.Join(t.TempDir(), "a\tb\nc\x01d'e\\f%sg\\th")
	require.NoError(t, os.Mkdir(odd, 0o700))

	// A shell value is read one line at a time, so the name for a host with no user manager has no new line.
	oddShell := filepath.Join(t.TempDir(), "a\tb\x01d'e\\f%sg\\th")
	require.NoError(t, os.Mkdir(oddShell, 0o700))

	// systemctl of systemd 257 writes the name of odd this way.
	escaped := filepath.Dir(odd) + `/a\tb\nc\001d\'e\\f%sg\\th`

	for name, tc := range map[string]struct{ shell, manager, want string }{
		"the manager has another value": {shell, managerSays("PATH=/bin", "TMPDIR="+unit), unit},
		"the manager has none":          {shell, managerSays("PATH=/bin", "NOT_TMPDIR=/x"), "/tmp"},
		"a value that systemctl quotes": {shell, managerSays("TMPDIR=$'" + spaced + "'"), spaced},
		"a missing folder in the shell": {shell + "/missing", managerSays("PATH=/bin"), "/tmp"},
		"a host with no user manager":   {shell, "return 1", shell},
		"control characters":            {shell, managerSays("TMPDIR=$'" + escaped + "'"), odd},
		"no manager and an odd name":    {oddShell, "return 1", oddShell},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, said := unitRead(t, tc.shell, tc.manager)

			assert.Equal(t, "-P\n-k\n/stand/work\n"+tc.want+"\n-P\n-i\n/stand/work\n"+tc.want+"\n", got)
			assert.Empty(t, said)
		})
	}
}

func TestUnitDiskScript_AMissingFolderThatAJobWouldUseFailsTheReadAndNamesTMPDIR(t *testing.T) {
	t.Parallel()

	missing := t.TempDir() + "/missing"
	script := `systemctl() { ` + managerSays("TMPDIR="+missing) + `; }; ` + host.UnitDiskScript

	out := proc.NewExecRunner("sh", "").Run(t.Context(), []string{"-c", script, "sh", t.TempDir()})

	require.NotZero(t, out.ExitCode, out.Stdout)
	assert.Contains(t, out.Stderr, "TMPDIR of a job on this host names "+missing+", which is not a folder")
}

func TestUnitDiskScript_DashKeepsANameWithLettersOutsideASCII(t *testing.T) {
	t.Parallel()

	dash, err := exec.LookPath("dash")
	if err != nil {
		t.Skip("no dash on this machine")
	}

	temp := filepath.Join(t.TempDir(), "t-ü ÿ Á-€-Ł")
	require.NoError(t, os.Mkdir(temp, 0o700))

	script := `df() { [ "$2" = -i ] || printf '%s\n' "$4"; }; systemctl() { ` + managerSays("TMPDIR=$'"+temp+"'") + `; }; ` + host.UnitDiskScript
	cmd := exec.CommandContext(t.Context(), dash, "-c", script, "sh", "/stand/work") //nolint:gosec // the script under test
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")

	out, err := cmd.CombinedOutput()

	require.NoError(t, err, string(out))
	assert.Equal(t, temp+"\n", string(out))
}

const (
	inodeHead = "Filesystem Inodes IUsed IFree IUse% Mounted on\n"
	inodeWork = "/dev/a 6553600 1000 6552600 1% /home\n"
	inodeTemp = "tmpfs 1048576 1048576 0 100% /tmp\n"
)

func TestParseDisk_AFileSystemWithNoFreeInodeSaysSo(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		inodes     string
		work, temp bool
	}{
		"the temporary folder": {inodeHead + inodeWork + inodeTemp, false, true},
		"the work folder":      {inodeHead + "/dev/a 100 100 0 100% /home\n" + inodeWork, true, false},
		"no inode table":       {"", false, false},
		"no inode limit":       {inodeHead + "/dev/a 0 0 0 - /home\n/dev/b - - - - /tmp\n", false, false},
		"another table":        {"Filesystem 512-blocks Used Available Capacity Mounted on\n" + inodeWork + inodeTemp, false, false},
		"one row only":         {inodeHead + inodeTemp, false, false},
	} {
		got, err := host.ParseDisk(dfHead + dfWork + dfTemp + tc.inodes)

		require.NoError(t, err, name)
		assert.Equal(t, tc.work, got.NoInodes, name)
		assert.Equal(t, tc.temp, got.TempNoInodes, name)
	}
}

func TestDiskFloor_RefusesAFileSystemWithNoFreeInodeAndSaysToDeleteFiles(t *testing.T) {
	t.Parallel()

	work := tempReading(900, 900)
	work.Disk.NoInodes = true
	temp := tempReading(900, 900)
	temp.Disk.TempNoInodes = true

	for want, status := range map[string]model.HostStatus{
		"work folder: the file system has no free inode":                                  work,
		"the file system /tmp of the temporary folder: the file system has no free inode": temp,
	} {
		err := host.DiskFloor(t.Context(), &stubHost{status: status}, 50)

		require.ErrorIs(t, err, host.ErrDiskLow, want)
		require.ErrorContains(t, err, want)
		require.ErrorContains(t, err, "Delete files there")
	}
}

func TestHostStatus_AFileSystemWithNoFreeInodeIsUnderTheFloor(t *testing.T) {
	t.Parallel()

	load := reading(0.1, 0)
	load.Disk = tempReading(900, 900).Disk
	load.Disk.TempNoInodes = true
	one := declared("h", &fakeReader{status: model.HostStatus{State: model.HostUp}, load: load})
	one.FloorGB = 50

	got := readOne(t, one)

	require.NotNil(t, got.DiskLow)
	assert.Equal(t, host.DiskLow{FloorGB: 50, TempFolder: "/tmp", TempFreeBytes: new(uint64(900) * gb), TempNoInodes: true}, *got.DiskLow)
}
