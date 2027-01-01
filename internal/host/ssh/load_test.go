package ssh_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

const loadCall = "timeout 8 sh -c"

// loadHead is the part of an answer that every host prints before the df text.
const loadHead = "beehest-load 0.42 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count 0\n"

// readAnswer returns what ReadLoad makes of a machine that answers the read with text.
func readAnswer(t *testing.T, text string) (model.HostLoad, error) {
	t.Helper()

	m := sshtest.New(hosttest.Working)
	m.Say = map[string]string{loadCall: text}
	h, _, _ := newHost(t, m, config())

	return h.ReadLoad(t.Context())
}

func TestReadHost_ReadsTheStateTheDiskAndTheLoadInOneCallForEveryWorkRoot(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		root, answer string
		want         model.HostState
	}{
		"absolute_root_up":            {sshtest.Root + "/work", loadHead + "beehest-df\n" + hosttest.DFBoth, model.HostUp},
		"absolute_root_draining":      {sshtest.Root + "/work", loadHead + "beehest-draining\nbeehest-df\n" + hosttest.DFBoth, model.HostDraining},
		"login_folder_root":           {"", loadHead + "beehest-df\n" + hosttest.DFBoth, model.HostUp},
		"folder_under_login_draining": {"~/work", loadHead + "beehest-draining\nbeehest-df\n" + hosttest.DFBoth, model.HostDraining},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := sshtest.New(hosttest.Working)
			m.Say = map[string]string{loadCall: tc.answer}
			h, _, _ := newHost(t, m, configRoot(tc.root))

			status, load, err := h.ReadHost(t.Context())

			require.NoError(t, err)
			assert.Equal(t, tc.want, status.State)
			assert.Equal(t, load.Disk, status.Disk)
			assert.Equal(t, 4, load.Cores)
			assert.Len(t, m.Calls, 1, "the state, the disk and the load come from one call of ssh")
		})
	}
}

func TestReadHost_AHostThatTheLinkCannotReachIsAbsentWithNoLoad(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Offline = true
	h, _, _ := newHost(t, m, config())

	status, load, err := h.ReadHost(t.Context())

	require.NoError(t, err)
	assert.Equal(t, model.HostAbsent, status.State)
	assert.Equal(t, model.HostLoad{}, load)
}

func TestReadLoad_ADrainingLineHoldsTheTextOfTheMarkerAndNoMore(t *testing.T) {
	t.Parallel()

	for _, text := range []string{"yes!", "eWVz eWVz"} {
		_, err := readAnswer(t, loadHead+"beehest-draining "+text+"\nbeehest-df\n"+hosttest.DFBoth)
		require.ErrorIs(t, err, ssh.ErrLoadText, text)
	}

	marker := base64.StdEncoding.EncodeToString([]byte(note("ana@desk", "kernel update").Line() + "\n"))
	got, err := readAnswer(t, loadHead+"beehest-draining "+marker+"\nbeehest-df\n"+hosttest.DFBoth)
	require.NoError(t, err)
	assert.True(t, got.Draining)
	assert.Equal(t, note("ana@desk", "kernel update"), got.Drain)

	_, err = readAnswer(t, loadHead+"beehest-draining\nbeehest-draining\nbeehest-df\n"+hosttest.DFBoth)
	require.ErrorIs(t, err, ssh.ErrLoadText)
}

func TestReadLoad_ReadsEveryFigureOfAFullAnswer(t *testing.T) {
	t.Parallel()

	text := "beehest-load 0.42 0.30 0.25\nbeehest-cores 4\nbeehest-pressure avg10=1.50\nbeehest-waiting-count 2\n" +
		"beehest-held default 1 4242 beehest-abc123.service\nbeehest-held default 2 4243\nbeehest-held gate 1 4244 session-3.scope\n" +
		"beehest-df\n" + hosttest.DFBoth

	got, err := readAnswer(t, text)
	require.NoError(t, err)

	assert.Equal(t, model.HostLoad{
		One: 0.42, Five: 0.30, Fifteen: 0.25, Cores: 4, Pressure: 1.5, PressureKnown: true,
		Disk:    model.DiskReading{FreeBytes: 94371840 * 1024, Readable: true},
		Waiting: 2,
		Held: []model.SlotHolder{
			{Class: "default", Lock: 1, PID: 4242, Unit: "beehest-abc123"},
			{Class: "default", Lock: 2, PID: 4243},
			{Class: "gate", Lock: 1, PID: 4244},
		},
	}, got)
}

func TestReadLoad_AHostWithNoPressureFileHasNoPressureAndNoSlotHeld(t *testing.T) {
	t.Parallel()

	got, err := readAnswer(t, loadHead+"beehest-df\n"+hosttest.DFBoth)
	require.NoError(t, err)

	assert.False(t, got.PressureKnown)
	assert.Zero(t, got.Pressure)
	assert.Empty(t, got.Held)
	assert.Equal(t, 4, got.Cores)
}

func TestReadLoad_RefusesAnAnswerItCannotReadWhole(t *testing.T) {
	t.Parallel()

	tail := "beehest-df\n" + hosttest.DFBoth

	cases := map[string]string{
		"empty_output":         "",
		"no_disk_part":         loadHead,
		"unreadable_disk":      loadHead + "beehest-df\ndf: cannot read the disk\n",
		"bad_load_number":      "beehest-load abc 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count 0\n" + tail,
		"negative_load":        "beehest-load -1 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count 0\n" + tail,
		"infinite_load":        "beehest-load Inf 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count 0\n" + tail,
		"two_load_figures":     "beehest-load 0.42 0.30\nbeehest-cores 4\nbeehest-waiting-count 0\n" + tail,
		"no_cores":             "beehest-load 0.42 0.30 0.25\nbeehest-cores\nbeehest-waiting-count 0\n" + tail,
		"zero_cores":           "beehest-load 0.42 0.30 0.25\nbeehest-cores 0\nbeehest-waiting-count 0\n" + tail,
		"missing_cores_line":   "beehest-load 0.42 0.30 0.25\nbeehest-waiting-count 0\n" + tail,
		"negative_waiting":     "beehest-load 0.42 0.30 0.25\nbeehest-cores 4\nbeehest-waiting-count -1\n" + tail,
		"load_line_twice":      loadHead + "beehest-load 0.42 0.30 0.25\n" + tail,
		"unknown_line":         loadHead + "beehest-mystery 1\n" + tail,
		"pressure_without_key": loadHead + "beehest-pressure 1.5\n" + tail,
		"two_pressure_figures": loadHead + "beehest-pressure avg10=1.5 avg60=2\n" + tail,
		"bad_pressure_number":  loadHead + "beehest-pressure avg10=high\n" + tail,
		"held_with_no_pid":     loadHead + "beehest-held default 1\n" + tail,
		"held_with_five_words": loadHead + "beehest-held default 1 4242 beehest-a.service extra\n" + tail,
		"held_bad_class":       loadHead + "beehest-held -x 1 4242\n" + tail,
		"held_lock_zero":       loadHead + "beehest-held default 0 4242\n" + tail,
	}

	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := readAnswer(t, text)

			require.ErrorIs(t, err, ssh.ErrLoadText)
			assert.Equal(t, model.HostLoad{}, got, "a reading that failed carries no figure")
		})
	}
}

func TestReadLoad_AnUnreadableDiskKeepsTheDiskError(t *testing.T) {
	t.Parallel()

	_, err := readAnswer(t, loadHead+"beehest-df\ndf: cannot read the disk\n")

	require.ErrorIs(t, err, host.ErrDiskText)
}

func TestReadLoad_AFailedCallIsAnErrorThatIsNotATimeout(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Fail = map[string]int{loadCall: 3}
	h, _, _ := newHost(t, m, config())

	_, err := h.ReadLoad(t.Context())

	require.ErrorIs(t, err, link.ErrCommand)
	assert.NotErrorIs(t, err, ssh.ErrNoAnswer)
}

func TestReadLoad_AMachineThatIsOfflineIsADroppedLink(t *testing.T) {
	t.Parallel()

	h, _, _ := newHost(t, sshtest.New(hosttest.Unreachable), config())

	_, err := h.ReadLoad(t.Context())

	require.ErrorIs(t, err, link.ErrDropped)
}

func TestReadLoad_MakesOneReadOnlyCallWithTheHostLimit(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Say = map[string]string{loadCall: loadHead + "beehest-df\n" + hosttest.DFBoth}
	h, _, _ := newHost(t, m, config())

	_, err := h.ReadLoad(t.Context())
	require.NoError(t, err)

	assert.Equal(t, 1, calledWith(m, loadCall), "the read is one call that the host limits with timeout")

	for _, call := range words(m) {
		assert.NotContains(t, call, "mkdir", "the read changes nothing")
	}
}

// hangingRunner answers every call that the read script makes only when the context ends, as a link that never answers. Other calls go to the machine.
type hangingRunner struct{ machine *sshtest.Machine }

func (r hangingRunner) Run(ctx context.Context, args []string) model.CommandResult {
	if !strings.Contains(strings.Join(args, " "), " timeout 8 ") {
		return r.machine.SSH().Run(ctx, args)
	}

	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
	}

	return model.CommandResult{ExitCode: 130, Stderr: "canceled"}
}

func TestReadLoad_ACancelledCallIsNotANoAnswer(t *testing.T) {
	t.Parallel()

	runner := hangingRunner{machine: sshtest.New(hosttest.Working)}

	h, err := ssh.New("gates", config(), runner)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = h.ReadLoad(ctx)

	require.Error(t, err)
	assert.NotErrorIs(t, err, ssh.ErrNoAnswer)
}

// localRunner runs the remote words of a call in a real shell on this machine, so the quoting and the script run as they do on the host.
// A locks file that is not empty replaces /proc/locks in the words, so a test can plan what the kernel lists.
// A first folder goes at the head of PATH in the words, so a test can put a fake tool first.
// A proc folder replaces the /proc of the holders, the fd tables and the cgroup files, so a test can plan them.
// A dir is the working folder of the shell, which the script reads as the login folder of the host.
// runtime is the runtime folder of the user, as the words of a shell. Without it there is none, so no test reads the one of this machine.
type localRunner struct{ locks, first, proc, dir, runtime string }

func (r localRunner) Run(ctx context.Context, args []string) model.CommandResult {
	at := 0

	for i, arg := range args {
		if arg == "--" {
			at = i

			break
		}
	}

	var stdout, stderr bytes.Buffer

	command := strings.Join(args[at+2:], " ")
	if r.locks != "" {
		command = strings.ReplaceAll(command, "/proc/locks", r.locks)
	}

	if r.proc != "" {
		command = strings.Replace(command, "proc=/proc\n", "proc="+r.proc+"\n", 1)
	}

	if r.first != "" {
		command = "PATH=" + r.first + ":$PATH; " + command
	}

	command = "export XDG_RUNTIME_DIR=" + cmp.Or(r.runtime, "/no-runtime-folder") + "; " + command

	cmd := exec.CommandContext(ctx, "sh", "-c", command) //nolint:gosec // the test runs the words that the adapter sent, under a real shell
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Dir = r.dir

	result := model.CommandResult{}

	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			result.ExitCode = exit.ExitCode()
		} else {
			result.ExitCode = 1
		}
	}

	result.Stdout, result.Stderr = stdout.String(), stderr.String()

	return result
}

// holdLock holds the lock file with a real flock until the test ends, and returns once the kernel lists the lock.
func holdLock(t *testing.T, lockFile string) {
	t.Helper()

	cmd := exec.CommandContext(context.WithoutCancel(t.Context()), "flock", lockFile, "sleep", "60") //nolint:gosec // the test holds a lock file of its own temp folder
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())

	t.Cleanup(func() {
		// A group that ended on its own gives ESRCH: nothing is left to stop.
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("kill the lock holder: %v", err)
		}

		var killed *exec.ExitError
		if err := cmd.Wait(); err != nil && !errors.As(err, &killed) {
			t.Errorf("wait for the lock holder: %v", err)
		}
	})
}

// markDrain puts the drain marker in the state folder of the root.
func markDrain(t *testing.T, root string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Join(root, ".beehest"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".beehest", "drain"), nil, 0o600))
}

func TestReadHost_TheRealScriptReadsTheDrainMarker(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	drained, free := t.TempDir(), t.TempDir()
	markDrain(t, drained)

	for root, want := range map[string]model.HostState{drained: model.HostDraining, free: model.HostUp} {
		h, err := ssh.New("gates", configRoot(root), localRunner{})
		require.NoError(t, err)

		status, _, err := h.ReadHost(t.Context())

		require.NoError(t, err)
		assert.Equal(t, want, status.State, root)
	}
}

func TestReadHost_TheRealScriptRefusesAWorkRootThatIsNotAFolder(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	login := t.TempDir()

	for name, root := range map[string]string{
		"absolute_root_that_is_not_there": filepath.Join(login, "missing"),
		"folder_under_login_not_there":    "~/missing",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, err := ssh.New("gates", configRoot(root), localRunner{dir: login})
			require.NoError(t, err)

			status, load, err := h.ReadHost(t.Context())

			require.ErrorIs(t, err, link.ErrCommand)
			require.ErrorContains(t, err, "is not a folder")
			assert.Equal(t, model.HostStatus{}, status)
			assert.Equal(t, model.HostLoad{}, load)
		})
	}
}

func TestReadHost_TheRealScriptResolvesTheWorkRootAsTheAdapterDoes(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	cases := map[string]struct{ root, folder string }{
		"empty_root_is_the_login_folder":  {"", ""},
		"tilde_slash_is_the_login_folder": {"~/", ""},
		"folder_under_the_login_folder":   {"~/work", "work"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			login := t.TempDir()
			target := filepath.Join(login, tc.folder)
			require.NoError(t, os.MkdirAll(target, 0o750))
			markDrain(t, target)

			h, err := ssh.New("gates", configRoot(tc.root), localRunner{dir: login})
			require.NoError(t, err)

			status, _, err := h.ReadHost(t.Context())

			require.NoError(t, err)
			assert.Equal(t, model.HostDraining, status.State, "the marker is in the folder that the root names")
		})
	}
}

func TestReadLoad_TheRealScriptOfAHostWithNoSlotFolderHoldsNothing(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("the read script reads /proc")
	}

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".beehest"), 0o750))

	h, err := ssh.New("gates", configRoot(root), localRunner{})
	require.NoError(t, err)

	got, err := h.ReadLoad(t.Context())

	require.NoError(t, err)
	assert.Empty(t, got.Held)
	assert.Zero(t, got.Waiting)
}

// statOf returns the Unix file record of the path.
func statOf(t *testing.T, file string) *syscall.Stat_t {
	t.Helper()

	info, err := os.Stat(file)
	require.NoError(t, err)

	st, ok := info.Sys().(*syscall.Stat_t) // os.Stat of a file on a Unix machine carries a Stat_t
	require.True(t, ok)

	return st
}

func TestHostDrain_AnEmptyMarkerIsADrainWithNoRecord(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	e := newEngine(t, root, "a")
	require.NoError(t, os.MkdirAll(filepath.Dir(e.drainFile()), 0o700))
	require.NoError(t, os.WriteFile(e.drainFile(), nil, 0o600))

	load := readRoot(t, root)
	assert.True(t, load.Draining)
	assert.Equal(t, model.DrainNote{}, load.Drain)

	require.NoError(t, os.WriteFile(e.drainFile(), []byte("back on Monday\n\x1b[31m"), 0o600))
	assert.Equal(t, model.DrainNote{Reason: "back on Monday [31m"}, readRoot(t, root).Drain)
}

func TestReadLoad_TheLineOfTheWholeHostNamesAJobUnitOrNoJob(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]model.WholeHostUse{
		"held beehest-abc":    {Held: true, Unit: "beehest-abc"},
		"held":                {Held: true},
		"held other.service":  {Held: true},
		"waiting beehest-abc": {Waiting: true, Unit: "beehest-abc"},
	} {
		got, err := readAnswer(t, loadHead+"beehest-whole "+text+"\nbeehest-df\n"+hosttest.DFBoth)
		require.NoError(t, err, text)
		assert.Equal(t, want, got.Whole, text)
	}

	for _, text := range []string{"", "free", "held beehest-abc more"} {
		_, err := readAnswer(t, loadHead+"beehest-whole "+text+"\nbeehest-df\n"+hosttest.DFBoth)
		require.ErrorIs(t, err, ssh.ErrLoadText, text)
	}
}
