//go:build linux

package proc_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
)

// A systemctl that hangs delays no kill: the group of a canceled step dies before the stop of its scope starts.
func TestExecRunner_ACancelKillsTheGroupBeforeItStopsTheScope(t *testing.T) {
	t.Parallel()

	fakes := newScopeFakes(t)
	pid, seen := filepath.Join(fakes.dir, "pid"), filepath.Join(fakes.dir, "seen")
	// The fake waits up to 2 seconds for the end of the step, which the signal of a kill needs, and then writes what it saw.
	require.NoError(t, exectest.Write(fakes.ctl, fmt.Sprintf(`#!/bin/sh
read -r p < %s
for i in $(seq 200); do
  case $(cut -d' ' -f3 "/proc/$p/stat" 2>/dev/null) in ''|Z|X) echo ended >> %[2]s; exit 0 ;; esac
  sleep 0.01
done
echo runs >> %[2]s
`, pid, seen)))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go func() {
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if data, err := os.ReadFile(pid); err == nil && len(data) > 0 { //nolint:gosec // a file of the test
				break
			}
		}

		cancel()
	}()

	fakes.runner(proc.ExecRunner{Binary: "sh", Reap: true}).Run(ctx, []string{"-c", `echo $$ > "$0"; exec sleep 60`, pid})

	got := lines(t, seen)
	require.NotEmpty(t, got, "no stop of the scope")
	assert.Equal(t, "ended", got[0])
}
