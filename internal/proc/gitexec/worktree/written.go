package worktree

import (
	"context"
	"regexp"
	"strings"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// newWork matches the reflog message of a call that wrote a commit with work of its own. A fast forward, a checkout and a reset took a commit in, and an amend, a cherry-pick and a rebase can hold the work of the commit before them.
var newWork = regexp.MustCompile(`^(?:commit(?: \((?:initial|merge)\))?: |revert: |(?:merge|pull)\b.*: Merge made by )`)

// WrittenIn returns the author name, the author email and the author time, with a NUL between them, of each commit that git first wrote in the worktree of git, as its reflog records it.
// A commit whose author time is not the time of the commit took its author from another commit. A worktree with no reflog gives none.
func WrittenIn(ctx context.Context, git gitexec.Runner) ([]string, error) {
	out := git.Run(proc.WithReadOnly(ctx), []string{"log", "-g", "--no-show-signature", "--format=%ct%x00%gs%x00%an%x00%ae%x00%at", "HEAD"})
	if err := GitExit("log", "the item folder", out); err != nil {
		return nil, err
	}

	var written []string

	for line := range strings.Lines(out.Stdout) {
		at, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00")
		message, author, _ := strings.Cut(rest, "\x00")

		if newWork.MatchString(message) && strings.HasSuffix(author, "\x00"+at) {
			written = append(written, author)
		}
	}

	return written, nil
}
