package exectest

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

// The word that marks the arguments of a test copy, and the files by which a held program and GroupStop talk.
const (
	copyMark    = "group-stop-copy"
	startedFile = "started"
	releaseFile = "release"
)

// Held writes the program name into folder. It marks its start, waits for GroupStop to release it and then runs answer, a line of shell.
func Held(folder, name, answer string) error {
	// The wait ends after half a minute, so no program outlives a test that failed.
	script := "#!/bin/sh\n: > '" + filepath.Join(folder, startedFile) + "'\n" +
		"n=0\nwhile [ ! -e '" + filepath.Join(folder, releaseFile) + "' ] && [ $n -lt 600 ]; do sleep 0.05; n=$((n+1)); done\n" + answer + "\n"

	return Write(filepath.Join(folder, name), script)
}

// TestCopy returns a command that runs the test named test again, in a copy of the test program that gets folder.
func TestCopy(ctx context.Context, test, folder string) *exec.Cmd {
	//nolint:gosec // the test program starts itself
	return exec.CommandContext(ctx, os.Args[0], "-test.run=^"+regexp.QuoteMeta(test)+"$", "-test.v", "--", copyMark, folder)
}

// InTestCopy reports whether this process is a copy that TestCopy started, and returns its folder. The copy drops hangups and interrupts from then on,
// as beehest does with a signal that was ignored when it started, so each program that it starts gets the default handling.
func InTestCopy() (string, bool) {
	args := flag.Args()
	if len(args) != 2 || args[0] != copyMark {
		return "", false
	}

	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP, os.Interrupt)

	return args[1], true
}

// GroupStop starts cmd as the leader of a process group of its own. When the held program in folder has started, or ctx has ended, it sends the group a
// hangup and an interrupt, releases the program and returns the result of cmd.
func GroupStop(ctx context.Context, cmd *exec.Cmd, folder string) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}

	awaitStart(ctx, folder)

	group := -cmd.Process.Pid

	return errors.Join(syscall.Kill(group, syscall.SIGHUP), syscall.Kill(group, syscall.SIGINT), Write(filepath.Join(folder, releaseFile), ""), cmd.Wait())
}

// CancelOnStart returns a context that ends when the held program in folder has started, as the context of a beehest command does at its stop.
func CancelOnStart(ctx context.Context, folder string) context.Context {
	stopped, stop := context.WithCancel(ctx)

	go func() {
		defer stop()

		awaitStart(stopped, folder)
	}()

	return stopped
}

// awaitStart returns when the held program in folder has started, or ctx has ended.
func awaitStart(ctx context.Context, folder string) {
	for ctx.Err() == nil && !exists(filepath.Join(folder, startedFile)) {
		time.Sleep(startPoll)
	}
}

// startPoll is the time between two looks for the start of a held program.
const startPoll = 10 * time.Millisecond

func exists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}
