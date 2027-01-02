package worktree

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// Work is what a commit holds apart from its message and its parents: the tree, and the identity and the time of its committer and of its author. An identity is a name and an email with a NUL between them.
// The engine writes a commit of an agent again with another message, and the new commit has the same Work.
type Work struct {
	Tree, Committer, Committed, Author, Authored string
}

// workFormat prints a Work for workOf.
const workFormat = "%T%x00%cn%x00%ce%x00%ct%x00%an%x00%ae%x00%at"

// workFields is the number of fields that workOf reads: the first one and those of workFormat.
const workFields = 8

// workOf reads a line of workFormat with one more field before it, which it returns as first.
func workOf(line string) (first string, work Work) {
	// The empty fields at the end keep a line that is cut short inside the list.
	f := append(strings.Split(strings.TrimSuffix(line, "\n"), "\x00"), make([]string, workFields)...)

	return f[0], Work{Tree: f[1], Committer: f[2] + "\x00" + f[3], Committed: f[4], Author: f[5] + "\x00" + f[6], Authored: f[7]}
}

var (
	// newWork matches the reflog message of a call that wrote a commit with work of its own.
	newWork = regexp.MustCompile(`^(?:commit(?: \((?:initial|merge)\))?: |revert: |(?:merge|pull)\b.*: Merge made by )`)
	// workAgain matches the message of a call that wrote a commit from the work of another one.
	workAgain = regexp.MustCompile(`^(?:commit \([a-z-]+\)|cherry-pick|(?:rebase|pull)\b.* \((?:pick|reword|edit|squash|fixup|continue)\)): `)
	// takenIn matches the message of a call that moved HEAD to a commit that was there, which a rebase and a cherry-pick do when they can.
	takenIn = regexp.MustCompile(`(?i): fast-forward$`)
)

// WrittenIn returns the work of each commit that git wrote in the worktree of git, as the HEAD reflog of that worktree records it, when the work also started there: an amend, a cherry-pick and a rebase keep the author and the author time of the commit that they start from.
// A commit whose author time is not the time of the commit took its author from another commit, so its work did not start there. A worktree with no reflog gives none.
func WrittenIn(ctx context.Context, git gitexec.Runner) ([]Work, error) {
	out := git.Run(proc.WithReadOnly(ctx), []string{"log", "-g", "--no-show-signature", "--format=%gs%x00" + workFormat, "HEAD"})
	if err := GitExit("log", "the item folder", out); err != nil {
		return nil, err
	}

	return startedHere(out.Stdout), nil
}

// startedHere returns the work of each commit that the lines of a reflog say git wrote there, when one of the lines also starts that work.
func startedHere(reflog string) (wrote []Work) {
	started := map[string]bool{}

	for line := range strings.Lines(reflog) {
		message, work := workOf(line)
		isNew := newWork.MatchString(message)

		if isNew && work.Authored == work.Committed {
			started[work.Author+work.Authored] = true
		}

		if (isNew || workAgain.MatchString(message)) && !takenIn.MatchString(message) {
			wrote = append(wrote, work)
		}
	}

	return slices.DeleteFunc(wrote, func(work Work) bool { return !started[work.Author+work.Authored] })
}
