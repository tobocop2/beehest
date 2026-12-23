package ssh

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"

	"github.com/tobocop2/beehest/internal/host/link"
)

const probeSeconds = 120 // the longest one probe may run on the host

// Probe runs script with `sh -c` in the work root as a unit of the user manager, so it has the PATH and the shell of a job, and returns what it printed.
// It is no job: it takes no slot, keeps no state on the host and banks nothing. A host declared credentials = "none" is checked before any call reaches it.
func (h *Host) Probe(ctx context.Context, script string) (string, error) {
	if err := h.CheckCredentials(ctx); err != nil {
		return "", err
	}

	out, err := h.probe(ctx, script)
	if errors.Is(err, link.ErrDropped) {
		return "", fmt.Errorf("the host %s was not reached: %w", h.target(), err)
	}

	return out, err
}

func (h *Host) probe(ctx context.Context, script string) (string, error) {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return "", err
	}

	encoded := base64.StdEncoding.EncodeToString([]byte(script))

	return h.run(ctx, "systemd-run", "systemd-run", "--user", "--wait", "--pipe", "--quiet", "--collect", "-p", "RuntimeMaxSec="+strconv.Itoa(probeSeconds),
		"-p", "WorkingDirectory="+root, "--", "sh", "-c", `eval "$(printf %s `+encoded+` | base64 -d)"`)
}
