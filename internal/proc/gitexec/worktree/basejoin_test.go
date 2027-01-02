package worktree

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// joinReads answers the reads of a join of a newer base that changed lib.txt, and fails the call with the number broken.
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
	case args[0] == "diff" && args[len(args)-2] == "base-of-start" && args[len(args)-1] == "base-of-head":
		return model.CommandResult{Stdout: "lib.txt\x00"}
	}

	return model.CommandResult{}
}

// readsOfAJoin is the number of git calls that a good read makes.
const readsOfAJoin = 8

func TestBaseJoin_AReadThatFailsIsAnErrorAndNamesNoFile(t *testing.T) {
	t.Parallel()

	good := &joinReads{}
	came, err := baseJoin{git: good, dir: "push", base: "base", start: "start", head: "head"}.names(t.Context(), []string{"lib.txt"})
	require.NoError(t, err)
	require.Equal(t, []string{"lib.txt"}, came, "control: the reads name the file")
	require.Equal(t, readsOfAJoin, good.calls)

	for broken := 1; broken <= readsOfAJoin; broken++ {
		t.Run("call "+strconv.Itoa(broken), func(t *testing.T) {
			t.Parallel()

			came, err := baseJoin{git: &joinReads{broken: broken}, dir: "push", base: "base", start: "start", head: "head"}.names(t.Context(), []string{"lib.txt"})

			require.ErrorContains(t, err, "in push exited with code 128: boom")
			assert.Empty(t, came)
		})
	}
}
