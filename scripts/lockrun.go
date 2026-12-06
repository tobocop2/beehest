//go:build ignore

// lockrun takes an exclusive flock on a lock file, then replaces itself with a command that every descendant shares the lock with.
//
//	go build -o <binary> scripts/lockrun.go
//	<binary> -wait <seconds> <lockfile> -- <command> [args...]
//
// Run the binary and not go run: go run reports every failure of the command as exit code 1 and hides the code 75.
// The command and each process it starts keep the file descriptor, so the kernel frees the lock when the last of them ends, however it ends.
// Exit codes: 2 for a usage or system error, 75 when the wait ends first, 127 when the command is not found, 126 when exec fails.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func main() {
	wait := flag.Int("wait", 900, "seconds to wait for the lock")
	flag.Parse()
	args := flag.Args()
	if len(args) < 3 || args[1] != "--" {
		fmt.Fprintln(os.Stderr, "usage: lockrun -wait <seconds> <lockfile> -- <command> [args...]")
		os.Exit(2)
	}
	f, err := os.OpenFile(args[0], os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, "lockrun:", err)
		os.Exit(2)
	}
	deadline := time.Now().Add(time.Duration(*wait) * time.Second)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if err != syscall.EWOULDBLOCK {
			fmt.Fprintln(os.Stderr, "lockrun:", err)
			os.Exit(2)
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "lockrun: timed out waiting for", args[0])
			os.Exit(75)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Go opens files close-on-exec. A duplicate shares the open file description, and so the lock, and it is not close-on-exec, so the command keeps the lock.
	if _, err := syscall.Dup(int(f.Fd())); err != nil {
		fmt.Fprintln(os.Stderr, "lockrun: dup:", err)
		os.Exit(2)
	}
	path, err := exec.LookPath(args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, "lockrun:", err)
		os.Exit(127)
	}
	fmt.Fprintln(os.Stderr, "lockrun:", syscall.Exec(path, args[2:], os.Environ()))
	os.Exit(126)
}
