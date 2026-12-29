package landlock_test

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
)

// stopOutput is the output of a command that a test reads while the command runs.
type stopOutput struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (o *stopOutput) Write(data []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.text.Write(data)
}

func (o *stopOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.text.String()
}

func TestSoftStop_ACommandUnderTheEnforcerWritesItsLastOutput(t *testing.T) {
	t.Parallel()
	exectest.TakeInterrupt()

	e := landlock.New()
	if err := e.Check(); err != nil {
		t.Skipf("Landlock cannot run on this machine: %v", err)
	}

	for name, network := range map[string]bool{"with_no_network": false, "with_its_own_network_space": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			plan := sandbox.Plan{Read: sandbox.SystemRead(), Write: append([]string{dir}, sandbox.SystemWrite()...), Network: network}
			ctx, cancel := context.WithCancel(proc.WithInterrupt(t.Context(), func() bool { return true }, time.Minute))
			defer cancel()

			out := &stopOutput{}
			child, stop, err := sandbox.Launch(ctx, e, plan, sandbox.Command{
				Argv:   []string{"sh", "-c", `trap 'echo closing; exit 0' INT; echo ready; while :; do sleep 0.1; done`},
				Dir:    dir,
				Env:    []string{"PATH=/usr/bin:/bin", "HOME=" + dir},
				Stdout: out,
				Stderr: out,
			})
			require.NoError(t, err)

			defer stop()

			require.Eventually(t, func() bool { return strings.Contains(out.String(), "ready") }, 30*time.Second, 20*time.Millisecond, out.String())

			start := time.Now()

			cancel()

			if err := child.Wait(); err != nil {
				t.Log(err) // the command ends by the cancel, so the error says nothing about its output
			}

			assert.Contains(t, out.String(), "closing")
			assert.Less(t, time.Since(start), 30*time.Second, "the stop returns when the group is empty, not after the grace")
		})
	}
}
