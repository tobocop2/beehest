package host_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// shell returns a real shell that runs script. The job runs to its end after the test ends its context, so it takes a context that the end of the test does not cancel.
func shell(t *testing.T, script string) *exec.Cmd {
	t.Helper()

	return exec.CommandContext(context.WithoutCancel(t.Context()), "sh", "-c", script) //nolint:gosec // the test runs the script that SlotWrap builds, under a real shell
}

func TestSlotWrap_ReturnsTheCommandAsItIsForAJobWithNoSlot(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "echo hi", host.SlotWrap(model.Slot{}, "'/x'", "'/m'", "echo hi"))
}

func TestSlotWrap_PutsTheCountTheClassAndTheCommandInTheScript(t *testing.T) {
	t.Parallel()

	script := host.SlotWrap(model.Slot{Class: "bench", Count: 4}, "/x/slots/bench", "/x/u.waiting", "echo hi")

	assert.Contains(t, script, `-le 4`)
	assert.Contains(t, script, `class bench on this host`)
	assert.Contains(t, script, `bh_d=/x/slots/bench;`)
	assert.Contains(t, script, `bh_m=/x/u.waiting;`)
	assert.Contains(t, script, "sleep 2;")
	assert.True(t, strings.HasSuffix(script, "echo hi") && len(script) > len("echo hi"), "the command ends the script")
}

func TestSlotWrap_AStopSignalWhileTheJobWaitsRemovesTheMarkerAndEndsTheJob(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	dir := t.TempDir()
	slot := model.Slot{Class: "bench", Count: 1}
	folder, marker := model.ShellQuote(filepath.Join(dir, "slots")), filepath.Join(dir, "m")

	holder := shell(t, host.SlotWrap(slot, folder, model.ShellQuote(filepath.Join(dir, "holder")), "touch "+model.ShellQuote(filepath.Join(dir, "held"))+"; "+exectest.LoopUntil("test -e "+model.ShellQuote(filepath.Join(dir, "release")))))
	require.NoError(t, holder.Start())
	t.Cleanup(func() {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "release"), nil, 0o600))
		require.NoError(t, holder.Wait())
	})

	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "held")); return err == nil }, 10*time.Second, 20*time.Millisecond, "the holder runs its command, so it holds the only slot")

	waiter := shell(t, host.SlotWrap(slot, folder, model.ShellQuote(marker), "true"))
	require.NoError(t, waiter.Start())
	require.Eventually(t, func() bool { _, err := os.Stat(marker); return err == nil }, 10*time.Second, 20*time.Millisecond, "the waiting job writes its marker")

	require.NoError(t, waiter.Process.Signal(syscall.SIGTERM))

	var exit *exec.ExitError

	require.ErrorAs(t, waiter.Wait(), &exit)
	assert.Equal(t, 143, exit.ExitCode())
	assert.NoFileExists(t, marker, "a job that is stopped while it waits leaves no marker")
}

// The stop trap belongs to the wait only. Once the job holds a slot, the signal takes its default action and ends the job at once, as it does for a job with no slot.
// A trap that stayed would hold the signal until the command ends, so this command sleeps far longer than the bound of the test.
func TestSlotWrap_AStopSignalWhileTheCommandRunsEndsTheJobAtOnce(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	job := shell(t, host.SlotWrap(model.Slot{Class: "bench", Count: 1}, model.ShellQuote(filepath.Join(dir, "slots")), model.ShellQuote(filepath.Join(dir, "m")), "touch "+model.ShellQuote(started)+"; sleep 60"))
	job.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, job.Start())
	t.Cleanup(func() {
		// The sleep outlives the script that the signal ended, so the test stops the whole group. A group with nothing left gives ESRCH, or EPERM on macOS.
		if err := syscall.Kill(-job.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, syscall.EPERM) {
			t.Errorf("stop the job group: %v", err)
		}
	})

	require.Eventually(t, func() bool { _, err := os.Stat(started); return err == nil }, 10*time.Second, 20*time.Millisecond, "the command starts")
	require.NoError(t, job.Process.Signal(syscall.SIGTERM))

	ended := make(chan error, 1)
	go func() { ended <- job.Wait() }()

	select {
	case err := <-ended:
		var exit *exec.ExitError

		require.ErrorAs(t, err, &exit)

		status, isUnix := exit.Sys().(syscall.WaitStatus)
		require.True(t, isUnix)
		assert.True(t, status.Signaled() && status.Signal() == syscall.SIGTERM, "the job ends by the signal, not by a trap that waits for the command")
	case <-time.After(10 * time.Second):
		t.Fatal("the job ignored the stop signal while its command ran, and would end only when the command ends")
	}
}

func TestSlotWrap_TheScriptRunsTheCommandAndKeepsItsExitStatusWhenASlotIsFree(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock is not on PATH")
	}

	dir := t.TempDir()
	script := host.SlotWrap(model.Slot{Class: "bench", Count: 1}, model.ShellQuote(filepath.Join(dir, "slots", "bench")), model.ShellQuote(filepath.Join(dir, "m")), "echo ran > "+model.ShellQuote(filepath.Join(dir, "out"))+"; exit 7")

	err := shell(t, script).Run()

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 7, exit.ExitCode())

	out, readErr := os.ReadFile(filepath.Join(dir, "out")) //nolint:gosec // the path is inside the temporary folder of the test
	require.NoError(t, readErr)
	assert.Equal(t, "ran\n", string(out))
	assert.NoFileExists(t, filepath.Join(dir, "m"), "a job that took a slot at once never shows the marker")
}

// oldSlotScript is the job script of a slotted job with no admission. A host with no admission key must get these bytes.
const oldSlotScript = `mkdir -p /x/slots/bench || exit 1; bh_d=/x/slots/bench; bh_m=/x/u.waiting; bh_w=0
trap 'rm -f "$bh_m"; exit 143' HUP INT TERM
bh_lock() {
flock -n "$1"; bh_rc=$?
case $bh_rc in 0 | 1) return "$bh_rc" ;; 126 | 127) echo "cannot run flock, which the limit of slot class bench needs. Install util-linux (flock) on the host" >&2 ;; *) echo "cannot take a slot of class bench: flock ended with exit $bh_rc" >&2 ;; esac
rm -f "$bh_m"; exit "$bh_rc"
}
until bh_i=1; while [ "$bh_i" -le 2 ]; do exec 9>"$bh_d/$bh_i.lock"; bh_lock 9 && break; exec 9>&-; bh_i=$((bh_i+1)); done; [ "$bh_i" -le 2 ]; do
[ "$bh_w" = 1 ] || { echo "waiting for a slot of class bench on this host"; bh_w=1; }; : > "$bh_m"; sleep 2; done
trap - HUP INT TERM; rm -f "$bh_m"
echo hi`

func TestSlotWrap_WithNoLimitsTheScriptEqualsTheOldScript(t *testing.T) {
	t.Parallel()

	slot := model.Slot{Class: "bench", Count: 2}

	assert.Equal(t, oldSlotScript, host.SlotWrap(slot, "/x/slots/bench", "/x/u.waiting", "echo hi"))
	assert.Equal(t, oldSlotScript, host.SlotWrapAdmitting(slot, host.Admission{}, "/x/slots/bench", "/x/u.waiting", "echo hi"))
	assert.Equal(t, "echo hi", host.SlotWrapAdmitting(model.Slot{}, host.Admission{TargetLoad: 1}, "/x/slots/bench", "/x/u.waiting", "echo hi"), "a job with no slot is never held")
}

func TestSlotWrap_ALimitOnlyReadsItsOwnKernelFile(t *testing.T) {
	t.Parallel()

	slot := model.Slot{Class: "bench", Count: 1}
	pressure := host.SlotWrapAdmitting(slot, host.Admission{MaxPressure: 20}, "/x/slots/bench", "/x/m", "true")
	load := host.SlotWrapAdmitting(slot, host.Admission{TargetLoad: 1.5}, "/x/slots/bench", "/x/m", "true")

	assert.Contains(t, pressure, "/proc/pressure/memory")
	assert.NotContains(t, pressure, "/proc/loadavg")
	assert.Contains(t, load, "/proc/loadavg")
	assert.NotContains(t, load, "/proc/pressure/memory")
}

// admitRun is one slotted job under an admission, with fake kernel files that the test rewrites.
type admitRun struct {
	t         *testing.T
	dir       string
	start     string
	admission host.Admission
}

// The fake figures. The busy load is far over every target that the tests set, for any count of cores.
const (
	idleLoad     = "0.00 0.00 0.00 1/100 1\n"
	busyLoad     = "100000000.00 0.00 0.00 1/100 1\n"
	idlePressure = "some avg10=0.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"
	busyPressure = "some avg10=60.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"
)

func newAdmitRun(t *testing.T, admission host.Admission) *admitRun {
	t.Helper()

	for _, tool := range []string{"flock", "nproc", "awk"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not on PATH")
		}
	}

	dir := t.TempDir()
	r := &admitRun{t: t, dir: dir, start: filepath.Join(dir, "started"), admission: admission}
	r.admission.LoadFile, r.admission.PressureFile = filepath.Join(dir, "loadavg"), filepath.Join(dir, "pressure")
	r.figures(idleLoad, idlePressure)

	return r
}

// figures replaces the fake kernel files. The rename is atomic, as a kernel read is, so the job never reads half a file.
func (r *admitRun) figures(load, pressure string) {
	r.t.Helper()

	for file, text := range map[string]string{r.admission.LoadFile: load, r.admission.PressureFile: pressure} {
		require.NoError(r.t, os.WriteFile(file+".new", []byte(text), 0o600))
		require.NoError(r.t, os.Rename(file+".new", file))
	}
}

// launch starts the job and returns its marker path and its output file.
func (r *admitRun) launch() (marker, out string) {
	r.t.Helper()

	return r.launchJob("", "touch "+model.ShellQuote(r.start), 1)
}

// launchJob starts a job of the class with count slots that runs command. The tag names its marker and its output file.
func (r *admitRun) launchJob(tag, command string, count int) (marker, out string) {
	r.t.Helper()

	marker, out = filepath.Join(r.dir, "m"+tag), filepath.Join(r.dir, "out"+tag)
	slots := model.ShellQuote(filepath.Join(r.dir, "slots", "bench"))
	cmd := shell(r.t, host.SlotWrapAdmitting(model.Slot{Class: "bench", Count: count}, r.admission, slots, model.ShellQuote(marker), command))
	log, err := os.Create(out) //nolint:gosec // the path is inside the temporary folder of the test
	require.NoError(r.t, err)
	r.t.Cleanup(func() { require.NoError(r.t, log.Close()) })

	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(r.t, cmd.Start())
	r.t.Cleanup(func() {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, syscall.EPERM) {
			r.t.Errorf("stop the job group: %v", err)
		}

		_ = cmd.Wait() //nolint:errcheck // the group was killed, so the exit status is the kill
	})

	return marker, out
}

func (r *admitRun) started() bool {
	_, err := os.Stat(r.start)

	return err == nil
}

// requireWaiting asserts that the job waits: the marker exists, the job said so, and the command did not run for longer than one retry.
func (r *admitRun) requireWaiting(marker, out string) {
	r.t.Helper()

	require.Eventually(r.t, func() bool { _, err := os.Stat(marker); return err == nil }, 10*time.Second, 20*time.Millisecond, "a waiting job writes its marker")
	assert.Never(r.t, r.started, 2500*time.Millisecond, 100*time.Millisecond, "the command must not run while a figure is over its limit")

	text, err := os.ReadFile(out) //nolint:gosec // the path is inside the temporary folder of the test
	require.NoError(r.t, err)
	assert.Contains(r.t, string(text), "waiting for a slot of class bench")
}

func (r *admitRun) requireStarts() {
	r.t.Helper()

	require.Eventually(r.t, r.started, 15*time.Second, 50*time.Millisecond, "the command runs")
}

func TestSlotWrap_AJobWaitsWhileTheLoadIsOverTheTarget(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{TargetLoad: 1.5})
	r.figures(busyLoad, idlePressure)
	marker, out := r.launch()
	r.requireWaiting(marker, out)

	r.figures(idleLoad, idlePressure)
	r.requireStarts()
}

func TestSlotWrap_APressureAtTheLimitAdmitsAndOnlyTheSomeLineCounts(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, pressure string }{
		{"the some line equals the limit", "some avg10=20.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"},
		{"the full line is over and the some line is under", "some avg10=1.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=60.00 avg60=0.00 avg300=0.00 total=0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newAdmitRun(t, host.Admission{MaxPressure: 20})
			r.figures(idleLoad, tc.pressure)
			r.launch()
			r.requireStarts()
		})
	}
}

func TestSlotWrap_AJobWaitsWhileThePressureIsOverTheLimit(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{MaxPressure: 20})
	r.figures(idleLoad, busyPressure)
	marker, out := r.launch()
	r.requireWaiting(marker, out)

	r.figures(idleLoad, idlePressure)
	r.requireStarts()
}

func TestSlotWrap_AJobWithTheFiguresUnderTheLimitsStartsAtOnceAndLeavesNoMarker(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{MaxPressure: 20, TargetLoad: 1.5})
	marker, _ := r.launch()
	r.requireStarts()

	assert.NoFileExists(t, marker)
}

func TestSlotWrap_AWaitingJobIsAdmittedWhenTheFiguresFall(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{MaxPressure: 20, TargetLoad: 1.5})
	r.figures(busyLoad, idlePressure)
	marker, out := r.launch()
	r.requireWaiting(marker, out)

	r.figures(idleLoad, busyPressure)
	assert.Never(t, r.started, 2500*time.Millisecond, 100*time.Millisecond, "a fall of the load alone does not admit a job while the pressure is over its limit")

	r.figures(idleLoad, idlePressure)
	r.requireStarts()
	assert.NoFileExists(t, marker)
}

func TestSlotWrap_AJobWaitsForTheSettleAfterAnAdmittedStart(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{TargetLoad: 1.5})
	stamp := filepath.Join(r.dir, "slots", ".admit.at")
	require.NoError(t, os.MkdirAll(filepath.Dir(stamp), 0o700))
	require.NoError(t, os.WriteFile(stamp, []byte(strconv.FormatInt(time.Now().Unix(), 10)+"\n"), 0o600))

	marker, out := r.launch()
	r.requireWaiting(marker, out)

	require.NoError(t, os.WriteFile(stamp, []byte("1\n"), 0o600))
	r.requireStarts()

	written, err := os.ReadFile(stamp) //nolint:gosec // the path is inside the temporary folder of the test
	require.NoError(t, err)
	assert.NotEqual(t, "1\n", string(written), "an admitted start stamps the second of its start")
}

// lockHeld reports whether another process holds the flock of the file. A file that does not exist is not held.
func lockHeld(t *testing.T, file string) bool {
	t.Helper()

	if _, err := os.Stat(file); err != nil {
		return false
	}

	err := exec.CommandContext(t.Context(), "flock", "-n", file, "true").Run() //nolint:gosec // the file is inside the temporary folder of the test
	if err == nil {
		return false
	}

	var exit *exec.ExitError

	return errors.As(err, &exit) // flock ran and answered that the lock is taken; any other error means flock did not run
}

// feedPressure answers every read of the fifo with text until the test ends, so a job that blocks on the fifo gets one reading per try.
func feedPressure(t *testing.T, fifo, text string) {
	t.Helper()

	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })

	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}

			// A writer opens the fifo without waiting, so it succeeds only while a reader has the other end open.
			fd, err := syscall.Open(fifo, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				continue
			}

			_, _ = syscall.Write(fd, []byte(text)) //nolint:errcheck // a reader that left has nothing to tell
			_ = syscall.Close(fd)
		}
	}()
}

// While one waiter is inside its check, a second waiter must not read the figures too. The fifo holds the first waiter inside the check until the test feeds it.
func TestSlotWrap_OnlyOneWaiterReadsTheFiguresAtATime(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{MaxPressure: 20})
	require.NoError(t, os.Remove(r.admission.PressureFile))
	require.NoError(t, syscall.Mkfifo(r.admission.PressureFile, 0o600))

	first, second := filepath.Join(r.dir, "start-1"), filepath.Join(r.dir, "start-2")
	r.launchJob("1", "touch "+model.ShellQuote(first), 2)
	r.launchJob("2", "touch "+model.ShellQuote(second), 2)

	require.Eventually(t, func() bool { return lockHeld(t, filepath.Join(r.dir, "slots", ".admit.lock")) }, 10*time.Second, 20*time.Millisecond, "one waiter is inside its check")
	time.Sleep(1500 * time.Millisecond)
	feedPressure(t, r.admission.PressureFile, idlePressure)

	started := func() int {
		n := 0

		for _, file := range []string{first, second} {
			if _, err := os.Stat(file); err == nil {
				n++
			}
		}

		return n
	}

	require.Eventually(t, func() bool { return started() > 0 }, 15*time.Second, 20*time.Millisecond, "a waiter starts once the figures are readable")
	assert.Never(t, func() bool { return started() > 1 }, 4*time.Second, 50*time.Millisecond, "the second waiter waits for the first waiter's settle")
}

// The command of an admitted job inherits no admit lock, so the lock is free for the other jobs of the host for as long as the command runs.
func TestSlotWrap_AnAdmittedJobLeavesTheAdmitLockFreeWhileItsCommandRuns(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{MaxPressure: 20, TargetLoad: 1.5})
	r.launchJob("", "touch "+model.ShellQuote(r.start)+"; sleep 60", 1)
	r.requireStarts()

	assert.True(t, lockHeld(t, filepath.Join(r.dir, "slots", "bench", "1.lock")), "the command holds its slot lock, so the probe reads a lock that is held")
	assert.False(t, lockHeld(t, filepath.Join(r.dir, "slots", ".admit.lock")), "the command holds no admit lock")
}

// A waiter holds the admit lock only inside its check, so the lock is free while the waiter sleeps between two tries.
func TestSlotWrap_AWaitingJobHoldsNoAdmitLockWhileItSleeps(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{MaxPressure: 20})
	r.figures(idleLoad, busyPressure)
	marker, out := r.launch()
	r.requireWaiting(marker, out)

	held := 0

	for range 12 {
		if lockHeld(t, filepath.Join(r.dir, "slots", ".admit.lock")) {
			held++
		}

		time.Sleep(100 * time.Millisecond)
	}

	assert.LessOrEqual(t, held, 2, "a check lasts a few milliseconds of each two second sleep, so a lock held in most samples is held across the sleep")
	assert.False(t, lockHeld(t, filepath.Join(r.dir, "slots", "bench", "1.lock")), "a waiter holds no slot lock")
}

func TestSlotWrap_ALoadAtTheTargetAdmits(t *testing.T) {
	t.Parallel()

	r := newAdmitRun(t, host.Admission{TargetLoad: 1})

	cores, err := exec.CommandContext(t.Context(), "nproc", "--all").Output()
	require.NoError(t, err)

	r.figures(strings.TrimSpace(string(cores))+".00 0.00 0.00 1/100 1\n", idlePressure)
	r.launch()
	r.requireStarts()
}

// A figure that cannot be read is not a figure under the limit, so the job waits.
func TestSlotWrap_AJobWaitsWhenAFigureIsEmptyOrMalformed(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		admit    host.Admission
		load     string
		pressure string
	}{
		{"an empty pressure file", host.Admission{MaxPressure: 20}, idleLoad, ""},
		{"a pressure file with no some line", host.Admission{MaxPressure: 20}, idleLoad, "full avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"},
		{"a pressure figure that is not a number", host.Admission{MaxPressure: 20}, idleLoad, "some avg10=abc avg60=0.00 avg300=0.00 total=0\n"},
		{"an empty load file", host.Admission{TargetLoad: 1.5}, "", idlePressure},
		{"a load figure that is not a number", host.Admission{TargetLoad: 1.5}, "abc 0.00 0.00 1/100 1\n", idlePressure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newAdmitRun(t, tc.admit)
			r.figures(tc.load, tc.pressure)
			marker, out := r.launch()
			r.requireWaiting(marker, out)
		})
	}
}
