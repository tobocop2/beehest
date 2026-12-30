package proc_test

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc"
)

// A caller that goes on either way gets no error for a process that is left: the function of WithLeft gets it, when there is one.
func TestKillGroupNoted_GivesAProcessThatIsLeftToTheFunctionOfTheContext(t *testing.T) {
	var noted []error

	note := func(ctx context.Context) context.Context {
		return proc.WithLeft(ctx, func(err error) { noted = append(noted, err) })
	}

	for name, under := range map[string]func(context.Context) context.Context{
		"a function": note,
		"none":       func(ctx context.Context) context.Context { return ctx },
	} {
		t.Run(name, func(t *testing.T) {
			cmd := startSleep(t)
			t.Setenv("PATH", fakePs(t, cmd.Process.Pid, 0, "echo no process"))

			require.NoError(t, proc.KillGroupNoted(under(t.Context()), cmd))
			requireEnds(t, cmd)
		})
	}

	require.Len(t, noted, 1)

	var left *proc.LeftError

	require.ErrorAs(t, noted[0], &left)
	assert.Contains(t, noted[0].Error(), "look at the process list")
	require.Error(t, left.Unwrap())
}

// Any other error of the kill stays the error of the caller.
func TestKillGroupNoted_ReturnsTheErrorOfAGroupWithNoMember(t *testing.T) {
	t.Parallel()

	cmd := startSleep(t)
	require.NoError(t, proc.KillGroup(cmd))
	requireEnds(t, cmd)

	require.ErrorIs(t, proc.KillGroupNoted(t.Context(), cmd), syscall.ESRCH)
}

// Each cancel of a group command gives what it left to the function of its context: a plain one, a soft stop that is not asked for, and a soft stop whose
// grace ran out.
func TestGroupCommand_EachCancelGivesAProcessThatIsLeftToTheFunctionOfTheContext(t *testing.T) {
	for name, under := range map[string]func(context.Context) context.Context{
		"plain": func(ctx context.Context) context.Context { return ctx },
		"a soft stop that is not asked for": func(ctx context.Context) context.Context {
			return proc.WithInterrupt(ctx, func() bool { return false }, time.Second)
		},
		"a soft stop whose grace ran out": func(ctx context.Context) context.Context {
			return proc.WithInterrupt(ctx, func() bool { return true }, 0)
		},
	} {
		t.Run(name, func(t *testing.T) {
			noted := make(chan error, 1)
			ctx, cancel := context.WithCancel(proc.WithLeft(under(t.Context()), func(err error) { noted <- err }))
			defer cancel()

			dir := t.TempDir()
			cmd := proc.GroupCommand(ctx, "sh", []string{"-c", `trap "" INT; : > up; exec sleep 60`}, dir)
			require.NoError(t, cmd.Start())
			require.Eventually(t, func() bool {
				_, err := os.Stat(filepath.Join(dir, "up"))

				return err == nil
			}, 10*time.Second, 10*time.Millisecond)
			t.Setenv("PATH", fakePs(t, cmd.Process.Pid, 0, "echo no process"))

			cancel()

			require.Error(t, cmd.Wait())

			require.Len(t, noted, 1, "the cancel gave nothing to the function of the context")

			var left *proc.LeftError

			require.ErrorAs(t, <-noted, &left)
		})
	}
}
