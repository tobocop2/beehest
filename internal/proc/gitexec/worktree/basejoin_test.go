package worktree

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// joinReads answers the reads of a join of a newer base that changed lib.txt beside a file of the item, and fails the call with the number broken.
type joinReads struct {
	broken int
	calls  int
}

func (r *joinReads) Run(_ context.Context, args []string) model.CommandResult {
	r.calls++

	switch {
	case r.calls == r.broken:
		return model.CommandResult{ExitCode: 128, Stdout: "lib.txt\x00", Stderr: "boom"}
	case args[1] == "--all":
		return model.CommandResult{Stdout: "base-of-" + args[2] + "\n"}
	case args[0] == "diff" && args[len(args)-2] == "start":
		return model.CommandResult{Stdout: "lib.txt\x00own.txt\x00"}
	case args[0] == "diff" && args[len(args)-1] == "base-of-head":
		return model.CommandResult{Stdout: "lib.txt\x00"}
	}

	return model.CommandResult{}
}

// readsOfAJoin is the number of git calls that a good read makes.
const readsOfAJoin = 7

func TestBaseJoin_AReadThatFailsIsAnErrorAndNamesNoFile(t *testing.T) {
	t.Parallel()

	good := &joinReads{}
	changed, err := baseJoin{git: good, dir: "push", start: "start", head: "head"}.committed(t.Context(), []string{"main"})
	require.NoError(t, err)
	require.Equal(t, []string{"own.txt"}, changed, "control: lib.txt came with the base")
	require.Equal(t, readsOfAJoin, good.calls)

	for broken := 1; broken <= readsOfAJoin; broken++ {
		t.Run("call "+strconv.Itoa(broken), func(t *testing.T) {
			t.Parallel()

			changed, err := baseJoin{git: &joinReads{broken: broken}, dir: "push", start: "start", head: "head"}.committed(t.Context(), []string{"main"})

			require.ErrorContains(t, err, "in push exited with code 128: boom")
			assert.Empty(t, changed)
		})
	}
}

// apartReads answers the reads of a move between two base commits of which neither holds the other. broken fails the second question about them.
type apartReads struct {
	broken bool
	asked  int
}

func (r *apartReads) Run(_ context.Context, args []string) model.CommandResult {
	switch args[1] {
	case "--all":
		return model.CommandResult{Stdout: "base-of-" + args[2] + "\n"}
	case "--is-ancestor":
		r.asked++
		if r.broken && r.asked == 2 {
			return model.CommandResult{ExitCode: 128, Stderr: "boom"}
		}

		return model.CommandResult{ExitCode: 1}
	}

	return model.CommandResult{}
}

func TestBaseJoin_AMoveBetweenTwoLinesOfTheBaseIsAnError(t *testing.T) {
	t.Parallel()

	_, err := baseJoin{git: &apartReads{}, dir: "push", start: "start", head: "head"}.committed(t.Context(), []string{"main"})
	require.ErrorIs(t, err, ErrNoOneBase)
	require.ErrorContains(t, err, "the base main")

	_, err = baseJoin{git: &apartReads{broken: true}, dir: "push", start: "start", head: "head"}.committed(t.Context(), []string{"main"})
	require.ErrorContains(t, err, "boom")
}
