//go:build linux

package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// startField is the place of the start time in a stat file, counted from the state, which is the first field after the name of the program.
const startField = 19

// StartTime returns the boot id and the clock ticks from that boot to the start of a process, so two processes that reuse one id differ.
// A missing process reads as ErrNoProcess. It reads /proc and needs no ps: the ps of busybox cannot show one process.
func StartTime(_ context.Context, pid int) (string, error) {
	return startTime("/proc", pid)
}

// startTime is StartTime with the folder of the process files.
func startTime(root string, pid int) (string, error) {
	stat, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "stat")) //nolint:gosec // the id is an integer
	if err != nil {
		return "", errors.Join(ErrNoProcess, err)
	}

	// The name of the program stands in parentheses and can hold spaces and parentheses, so the fields start after the last ")".
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	if len(fields) <= startField {
		return "", fmt.Errorf("read the start time of process %d: the stat file is too short: %q", pid, stat)
	}

	boot, err := os.ReadFile(filepath.Join(root, "sys", "kernel", "random", "boot_id")) //nolint:gosec // a fixed file of the system
	if err != nil {
		return "", fmt.Errorf("read the start time of process %d: %w", pid, err)
	}

	return strings.TrimSpace(string(boot)) + " " + fields[startField], nil
}
