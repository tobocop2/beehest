package gitbin_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/internal/gitbin"
)

// always is a count of held calls that no test reaches.
const always = 99

// fakeGit is a git that prints the number of its call and ends with code. In its first held calls it leaves a child that keeps the output open.
type fakeGit struct {
	held, code int
	limit      time.Duration
}

// run gives the call to the fake git and returns the result and how many times the fake ran.
func (f fakeGit) run(ctx context.Context, t *testing.T) (model.CommandResult, int) {
	t.Helper()

	dir := t.TempDir()
	log, program := filepath.Join(dir, "calls"), filepath.Join(dir, "git")
	script := fmt.Sprintf("#!/bin/sh\necho call >> '%s'\nn=$(grep -c call '%s')\necho \"try $n\"\nif [ \"$n\" -le %d ]; then sleep 5 & fi\nexit %d\n", log, log, f.held, f.code)
	require.NoError(t, exectest.Write(program, script))

	done := gitbin.Run(ctx, proc.ExecRunner{Binary: program, Timeout: f.limit}, []string{"status"})

	calls, err := os.ReadFile(log) //nolint:gosec // a file of the test
	require.NoError(t, err)

	return done, strings.Count(string(calls), "call")
}

func TestRun_AReadWhoseOutputStaysOpenOnceGivesTheOutputOfTheSecondCall(t *testing.T) {
	t.Parallel()

	done, calls := fakeGit{held: 1}.run(proc.WithReadOnly(t.Context()), t)

	assert.Equal(t, model.CommandResult{Stdout: "try 2\n"}, done, "the output of the first call is dropped")
	assert.Equal(t, 2, calls)
}

func TestRun_AReadWhoseOutputStaysOpenTwiceFailsAndSaysThatGitEnded(t *testing.T) {
	t.Parallel()

	done, calls := fakeGit{held: always}.run(proc.WithReadOnly(t.Context()), t)

	assert.Equal(t, 2, calls, "the call is repeated once only")
	assert.Equal(t, model.ExitOutputOpen, done.ExitCode)
	assert.True(t, done.OutputOpen)
	assert.Empty(t, done.Stdout, "no caller reads an output that can be incomplete")
	assert.Equal(t, "git: git ended with no error, but another process kept its output open, so the output can be incomplete", done.Stderr)
}

func TestRun_ACallThatIsNotMarkedAsAReadRunsOnce(t *testing.T) {
	t.Parallel()

	done, calls := fakeGit{held: always}.run(t.Context(), t)

	assert.Equal(t, 1, calls)
	assert.Equal(t, model.ExitOutputOpen, done.ExitCode)
}

func TestRun_AReadThatGitEndsWithAnErrorRunsOnceAlsoWhenItsOutputStaysOpen(t *testing.T) {
	t.Parallel()

	for _, held := range []int{0, always} {
		done, calls := fakeGit{held: held, code: 7}.run(proc.WithReadOnly(t.Context()), t)

		assert.Equal(t, 1, calls)
		assert.Equal(t, 7, done.ExitCode, "the exit code is the one of git")
		assert.False(t, done.OutputOpen)
	}
}

func TestRun_TheTimeLimitHoldsForBothTriesTogether(t *testing.T) {
	t.Parallel()

	// Each try alone needs one second for the wait of the runner, so both need more than the limit and one needs less.
	done, _ := fakeGit{held: always, limit: 1500 * time.Millisecond}.run(proc.WithReadOnly(t.Context()), t)

	assert.True(t, done.TimedOut)
	assert.NotEqual(t, model.ExitOutputOpen, done.ExitCode)
}

func TestRun_AReadWhoseContextEndsWhileItsOutputIsOpenIsNotRepeated(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(proc.WithReadOnly(t.Context()), 800*time.Millisecond)
	defer cancel()

	done, calls := fakeGit{held: always}.run(ctx, t)

	assert.Equal(t, 1, calls)
	assert.True(t, done.TimedOut)
}
