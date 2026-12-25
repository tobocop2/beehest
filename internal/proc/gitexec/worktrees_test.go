package gitexec_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
)

func mkfifo(path string) error { return syscall.Mkfifo(path, 0o600) }

// movedNote is the note of a move in the record of the worktree item.
func movedNote(l engineLayout) string {
	return filepath.Join(l.clone, ".git", "worktrees", "item", "gitdir.beehest")
}

// listed returns the folders of the worktrees that git lists for the clone.
func listed(t *testing.T, l engineLayout) []string {
	t.Helper()

	var found []string

	for line := range strings.Lines(plainGit(t, l.clone, "worktree", "list", "--porcelain") + "\n") {
		if tree, ok := strings.CutPrefix(strings.TrimSpace(line), "worktree "); ok {
			found = append(found, tree)
		}
	}

	return found
}

func TestWorktreeCommands_KeepTheRecordsInStepUnderEachEnforcer(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	underEach(t, func(t *testing.T, guard gitexec.Guard) {
		t.Helper()

		l := newEngineLayout(t)
		run := gitexec.NewRepositories(l.repos, guard).Runner(l.clone, callLimit)
		second, moved := filepath.Join(l.root, "trees", "p", "second"), filepath.Join(l.root, "moved")

		out := run.Run(t.Context(), []string{"worktree", "add", "-q", "--detach", second, l.rev})
		require.Zero(t, out.ExitCode, out.Stderr)

		out = run.Run(t.Context(), []string{"worktree", "move", l.tree, moved})
		require.Zero(t, out.ExitCode, out.Stderr)
		assert.Equal(t, []string{l.clone, moved, second}, listed(t, l))
		assert.Contains(t, plainGit(t, moved, "status", "--porcelain"), "a.txt", "the changes moved too")
		assert.NoDirExists(t, l.tree)

		out = run.Run(t.Context(), []string{"worktree", "remove", moved})
		assert.NotZero(t, out.ExitCode, "git keeps a folder with changes")
		assert.FileExists(t, filepath.Join(moved, "u.txt"))

		out = run.Run(t.Context(), []string{"worktree", "remove", "--force", moved})
		require.Zero(t, out.ExitCode, out.Stderr)
		assert.NoDirExists(t, moved)
		assert.Equal(t, []string{l.clone, second}, listed(t, l))
	})
}

func TestWorktreePrune_DropsOnlyTheRecordOfAFolderThatIsGone(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	underEach(t, func(t *testing.T, guard gitexec.Guard) {
		t.Helper()

		l := newEngineLayout(t)
		gone := filepath.Join(l.root, "gone")
		run := gitexec.NewRepositories(l.repos, guard).Runner(l.clone, callLimit)
		plainGit(t, l.clone, "worktree", "add", "-q", "--detach", gone, l.rev)
		require.NoError(t, os.RemoveAll(gone))

		out := run.Run(t.Context(), []string{"worktree", "prune"})
		require.Zero(t, out.ExitCode, out.Stderr)
		assert.Equal(t, []string{l.clone, l.tree}, listed(t, l))
	})
}

func TestWorktreeAdd_ACallThatFailsLeavesNoFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	l := newEngineLayout(t)
	run := gitexec.NewRepositories(l.repos, gitexectest.Guard()).Runner(l.clone, callLimit)
	second := filepath.Join(l.root, "second")

	assert.NotZero(t, run.Run(t.Context(), []string{"worktree", "add", "-q", second, "no-such-revision"}).ExitCode)
	assert.NoDirExists(t, second)
}

func TestWorktreeMove_IsRefusedWhenTheFolderCannotMove(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	l := newEngineLayout(t)
	run := gitexec.NewRepositories(l.repos, gitexectest.Guard()).Runner(l.clone, callLimit)
	moved := filepath.Join(l.root, "moved")

	assert.NotZero(t, run.Run(t.Context(), []string{"worktree", "move", l.tree, l.repos}).ExitCode, "the new place exists")
	assert.NotZero(t, run.Run(t.Context(), []string{"worktree", "move", filepath.Join(l.root, "marks"), moved}).ExitCode, "no record names the folder")

	plainGit(t, l.clone, "worktree", "lock", l.tree)
	assert.NotZero(t, run.Run(t.Context(), []string{"worktree", "move", l.tree, moved}).ExitCode, "the worktree is locked")

	assert.DirExists(t, l.tree)
	assert.NoFileExists(t, movedNote(l))
}

// An engine can end between the note of a move and the write of the record. The next add, move or prune ends the move, or takes the note back.
func TestWorktreeMove_AMoveThatStoppedHalfWayIsEndedByTheNextStart(t *testing.T) { //nolint:paralleltest // t.Setenv changes the git config of the process
	ownerGit(t)

	for name, renamed := range map[string]bool{"before the rename": false, "after the rename": true} { //nolint:paralleltest // the parent sets the environment
		t.Run(name, func(t *testing.T) {
			l := newEngineLayout(t)
			moved := filepath.Join(l.root, "moved")
			want := l.tree

			require.NoError(t, os.WriteFile(movedNote(l), []byte(filepath.Join(moved, ".git")+"\n"), 0o600))

			if renamed {
				require.NoError(t, os.Rename(l.tree, moved))

				want = moved
			}

			out := gitexec.NewRepositories(l.repos, gitexectest.Guard()).Runner(l.clone, callLimit).Run(t.Context(), []string{"worktree", "prune"})
			require.Zero(t, out.ExitCode, out.Stderr)

			assert.Equal(t, []string{l.clone, want}, listed(t, l))
			assert.Contains(t, plainGit(t, want, "status", "--porcelain"), "a.txt", "the work of the item is kept")
			assert.NoFileExists(t, movedNote(l))
		})
	}
}
