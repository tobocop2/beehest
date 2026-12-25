package exectest

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

const gonePoll = 50 * time.Millisecond

// LoopUntil returns a shell loop that waits until the shell command cond succeeds.
//
// The loop also ends when the test process that called LoopUntil is gone. A killed test run runs no cleanup, so the file that cond waits for never comes.
// Do not run the loop where it cannot signal the test process: in a sandbox that refuses signals, in another PID namespace or as another user. There it ends at
// once.
func LoopUntil(cond string) string {
	return fmt.Sprintf("until %s || ! kill -0 %d 2>/dev/null; do sleep %g; done", cond, os.Getpid(), gonePoll.Seconds())
}

// AwaitGone returns when no process has the id pid. A stand-in server calls it with the id of its test process and then ends.
//
// A sandbox can refuse the signal to a process that lives, so only the answer "no such process" counts.
func AwaitGone(pid int) {
	for !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		time.Sleep(gonePoll)
	}
}
