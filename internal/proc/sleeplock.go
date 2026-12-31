package proc

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tobocop2/beehest/internal/model"
)

// sleepLockEnd is how long Release waits for the lock command to end after it told the command to.
const sleepLockEnd = 5 * time.Second

// SleepLock keeps an idle machine awake through a system command that ends with this process. It is not safe for concurrent use.
type SleepLock struct {
	goos, path string
	// say gets one line when the machine can sleep although the caller asked for the lock. The lock then stays off.
	say   func(string)
	off   bool
	cmd   *exec.Cmd
	input io.Closer
	ended chan error
	said  *Tail
}

// NewSleepLock builds the lock of the system goos. It looks up the lock command on path, a PATH value.
func NewSleepLock(goos, path string, say func(string)) *SleepLock {
	return &SleepLock{goos: goos, path: path, say: say}
}

// sleepLockCommand is the command that holds the idle sleep lock of the system for the process pid, or nil for a system with none. caffeinate watches that
// process itself. systemd-inhibit holds the lock while cat runs, and cat reads a pipe of the process.
func sleepLockCommand(goos string, pid int) []string {
	switch goos {
	case "darwin":
		return []string{"caffeinate", "-i", "-w", strconv.Itoa(pid)}
	case "linux":
		return []string{"systemd-inhibit", "--what=idle", "--who=beehest", "--why=a run is active", "cat"}
	default:
		return nil
	}
}

// Hold takes the lock. A call while the lock is held does nothing.
func (l *SleepLock) Hold() {
	if l.off {
		return
	}

	if l.cmd != nil {
		select {
		case err := <-l.ended:
			l.giveUp(fmt.Sprintf("%s ended: %v %s", l.cmd.Path, err, strings.TrimSpace(l.said.Text())))
			l.cmd = nil
		default:
		}

		return
	}

	if err := l.start(); err != nil {
		l.giveUp(err.Error())
	}
}

func (l *SleepLock) giveUp(why string) {
	l.off = true
	l.say("the machine can sleep during a run: " + why)
}

// command builds the lock command, not yet started.
func (l *SleepLock) command() (*exec.Cmd, error) {
	argv := sleepLockCommand(l.goos, os.Getpid())
	if argv == nil {
		return nil, fmt.Errorf("beehest has no sleep lock for %s", l.goos)
	}

	binary, err := LookPath(argv[0], l.path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", argv[0], err)
	}

	cmd := exec.Command(binary, argv[1:]...) //nolint:gosec,noctx // a fixed command of the system, which ends with this process
	// A group of its own, so a Ctrl-C of the terminal reaches only beehest, which then releases the lock.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	return cmd, nil
}

func (l *SleepLock) start() error {
	cmd, err := l.command()
	if err != nil {
		return err
	}

	said := NewTail(model.ReportLimit)
	cmd.Stderr, cmd.WaitDelay = said, sleepLockEnd

	input, err := lockInput(l.goos, cmd)
	if err == nil {
		err = cmd.Start()
	}

	if err != nil {
		return err
	}

	l.cmd, l.input, l.ended, l.said = cmd, input, endOf(cmd), said

	return nil
}

// lockInput is the pipe that the lock command reads, and nil for caffeinate, which reads none.
func lockInput(goos string, cmd *exec.Cmd) (io.Closer, error) {
	if goos == "darwin" {
		return nil, nil
	}

	return cmd.StdinPipe()
}

// tellToEnd closes the input of a command that reads one, and signals a command that reads none. A failure leaves the command to the kill of Release.
func (l *SleepLock) tellToEnd() {
	if l.input == nil {
		_ = l.cmd.Process.Signal(syscall.SIGTERM) //nolint:errcheck // a command that is gone already needs no signal

		return
	}

	_ = l.input.Close()
}

// endOf gives the end of the started command, once.
func endOf(cmd *exec.Cmd) chan error {
	ended := make(chan error, 1)

	go func() { ended <- cmd.Wait() }()

	return ended
}

// Release lets the machine sleep again. A call while the lock is not held does nothing.
func (l *SleepLock) Release() {
	if l.cmd == nil {
		return
	}

	l.tellToEnd()

	select {
	case <-l.ended: //nolint:errcheck // the end of the command counts, not its exit status
	case <-time.After(sleepLockEnd):
		_ = KillGroup(l.cmd) //nolint:errcheck // a command that is gone already needs no kill
		<-l.ended            //nolint:errcheck // the end of the command counts, not its exit status
	}

	l.cmd = nil
}
