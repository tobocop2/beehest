//go:build !linux

package proc

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// StartTime returns the start time of a process as ps prints it, so two processes that reuse one id differ. A missing process reads as ErrNoProcess.
func StartTime(ctx context.Context, pid int) (string, error) {
	cmd := exec.CommandContext(ctx, "ps", "-o", "lstart=", "-p", strconv.Itoa(pid)) //nolint:gosec // fixed binary name, the id is an integer
	cmd.Env = []string{"LC_ALL=C"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	out, err := cmd.Output()

	started := strings.TrimSpace(string(out))
	if started == "" {
		return "", errors.Join(ErrNoProcess, err)
	}

	return started, nil
}
