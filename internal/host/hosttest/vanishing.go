package hosttest

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// VanishedCommit is the commit that the host of Vanishing holds at its first look.
const VanishedCommit = "1111111111111111111111111111111111111111"

// holdsNot is the exit code with which the question for a commit answers that the repository does not hold it.
const holdsNot = 4

// Vanishing is the command line of a build host whose one repository, tree under folder, holds VanishedCommit with no remote at the first look
// and holds no commit after that. A call that is not one of the look goes to inner.
func Vanishing(inner proc.Runner, folder string) proc.Runner { //nolint:ireturn // the fake stands for the runner contract
	return &vanishing{inner: inner, folder: folder}
}

type vanishing struct {
	inner  proc.Runner
	folder string
	listed atomic.Bool
}

// Run answers the calls of a look. It reads the words without the quotes of the ssh command line.
func (v *vanishing) Run(ctx context.Context, args []string) model.CommandResult {
	words := strings.ReplaceAll(strings.Join(args, " "), "'", "")

	switch {
	// The question for a commit comes first: its script lists files too.
	case strings.Contains(words, "cat-file"):
		return model.CommandResult{ExitCode: holdsNot}
	case strings.Contains(words, "find -H"):
		return model.CommandResult{Stdout: v.folder + "/tree/.git\x00"}
	case strings.Contains(words, "refs/stash"), strings.Contains(words, "worktree list"):
		return model.CommandResult{}
	case strings.Contains(words, "for-each-ref"):
		if v.listed.Swap(true) {
			return model.CommandResult{}
		}

		return model.CommandResult{Stdout: "commit\t" + VanishedCommit + "\t\t\trefs/heads/main\n"}
	case strings.Contains(words, "--get-regexp"):
		return model.CommandResult{ExitCode: 1}
	}

	return v.inner.Run(ctx, args)
}
