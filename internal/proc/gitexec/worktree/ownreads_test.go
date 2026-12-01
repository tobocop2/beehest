package worktree_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// ownReads is the owner reads over the clone rig, with a disk that holds the floor.
func ownReads(r *cloneRig) worktree.OwnReads {
	return worktree.OwnReads{
		Project: r.project,
		Forges:  func(model.Project) (forge.Forge, error) { return nil, errNoForge },
		Clones:  r.clones,
		Disk:    func(context.Context, string) error { return nil },
	}
}

// feature adds the branch feat to the remote with one new file, and returns its commit.
func (r *cloneRig) feature(t *testing.T) string {
	t.Helper()

	git(t, r.remote, "checkout", "-q", "-b", "feat")
	require.NoError(t, os.WriteFile(filepath.Join(r.remote, "new.txt"), []byte("hello\n"), 0o600))
	git(t, r.remote, "add", "new.txt")
	git(t, r.remote, "commit", "-q", "-m", "feat")

	return out(t, r.remote, "rev-parse", "HEAD")
}

func TestOwnReads_TipMakesTheCloneAndReadsTheTipOfTheBaseAtTheSource(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	main := out(t, r.remote, "rev-parse", "main")

	got, err := ownReads(r).Tip(t.Context(), "main")

	require.NoError(t, err)
	assert.Equal(t, main, got)
	assert.DirExists(t, filepath.Join(r.clone, ".git"), "the clone was missing and is made")
}

func TestOwnReads_TipFailsBeforeAnyCloneWhenTheDiskIsLowTheSourceIsGoneOrTheBranchIsMissing(t *testing.T) {
	t.Parallel()

	low := newCloneRig(t)
	reads := ownReads(low)
	reads.Disk = func(context.Context, string) error { return errNoLane }

	_, err := reads.Tip(t.Context(), "main")
	require.ErrorIs(t, err, errNoLane)
	require.ErrorContains(t, err, "make the clone of project p")
	assert.NoDirExists(t, low.clone, "no clone under the floor")

	noSource := newCloneRig(t)
	noSource.project.Source = ""
	_, err = ownReads(noSource).Tip(t.Context(), "main")
	require.ErrorIs(t, err, errNoForge)

	blocked := newCloneRig(t)
	blocked.blockPushRepository()
	_, err = ownReads(blocked).Tip(t.Context(), "main")
	require.Error(t, err)

	absent := newCloneRig(t)
	_, err = ownReads(absent).Tip(t.Context(), "absent")
	require.ErrorContains(t, err, `read the base branch "absent"`)
}

func TestOwnReads_ReadFetchesTheHeadAndTheTipIntoTheCloneAndReturnsItsRunner(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)
	tip := out(t, r.remote, "rev-parse", "main")
	head := r.feature(t)

	runner, err := ownReads(r).Read(t.Context(), tip, head)

	require.NoError(t, err)
	assert.Equal(t, head, strings.TrimSpace(runner.Run(t.Context(), []string{"rev-parse", head + "^{commit}"}).Stdout), "the runner reads the clone, which holds the head")
}

func TestOwnReads_ReadFailsWhenTheSourceIsUnknownOrDoesNotServeACommit(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)

	noSource := ownReads(r)
	noSource.Project.Source = ""
	_, err := noSource.Read(t.Context(), strings.Repeat("a", 40), strings.Repeat("b", 40))
	require.ErrorIs(t, err, errNoForge)

	_, err = ownReads(r).Read(t.Context(), out(t, r.remote, "rev-parse", "main"), strings.Repeat("b", 40))
	require.ErrorContains(t, err, "fetch the commit "+strings.Repeat("b", 40))
}

func TestOwnReads_ContainsSaysWhetherTheHeadHoldsTheTipAndFailsOnACommitThatIsNotThere(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)
	tip := out(t, r.remote, "rev-parse", "main")
	head := r.feature(t)

	git(t, r.remote, "checkout", "-q", "--orphan", "other")
	git(t, r.remote, "commit", "-q", "--allow-empty", "-m", "unrelated")
	other := out(t, r.remote, "rev-parse", "HEAD")

	reads := ownReads(r)
	runner, err := reads.Read(t.Context(), tip, head)
	require.NoError(t, err)
	_, err = reads.Read(t.Context(), tip, other)
	require.NoError(t, err)

	contained, err := reads.Contains(t.Context(), runner, tip, head)
	require.NoError(t, err)
	assert.True(t, contained, "the head is ahead of the tip")

	contained, err = reads.Contains(t.Context(), runner, tip, other)
	require.NoError(t, err)
	assert.False(t, contained, "a head with no history in common is behind the base")

	_, err = reads.Contains(t.Context(), runner, tip, strings.Repeat("c", 40))
	require.ErrorContains(t, err, "git merge-base in p exited with code")
}

func TestOwnReads_RawChangeAndTextChangeShowTheChangeOfTheHeadAgainstTheTipAndFailOnACommitThatIsNotThere(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)
	tip := out(t, r.remote, "rev-parse", "main")
	head := r.feature(t)

	reads := ownReads(r)
	runner, err := reads.Read(t.Context(), tip, head)
	require.NoError(t, err)

	raw, err := reads.RawChange(t.Context(), runner, tip, head)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(raw, "\x00new.txt\x00"), "a null separated raw entry that ends with the path: %q", raw)

	text, err := reads.TextChange(t.Context(), runner, tip, head)
	require.NoError(t, err)
	assert.Contains(t, text, "+hello")

	missing := strings.Repeat("d", 40)

	_, err = reads.RawChange(t.Context(), runner, missing, head)
	require.ErrorContains(t, err, "git diff in p exited with code")

	_, err = reads.TextChange(t.Context(), runner, missing, head)
	require.ErrorContains(t, err, "git diff in p exited with code")
}

func TestOwnReads_ReadFetchesATipThatTheCloneLacksAlongWithTheHead(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	r.cloned(t)
	head := r.feature(t)

	git(t, r.remote, "checkout", "-q", "main")
	git(t, r.remote, "commit", "-q", "--allow-empty", "-m", "base moved")
	tip := out(t, r.remote, "rev-parse", "HEAD")

	runner, err := ownReads(r).Read(t.Context(), tip, head)

	require.NoError(t, err)
	assert.Equal(t, tip, strings.TrimSpace(runner.Run(t.Context(), []string{"rev-parse", tip + "^{commit}"}).Stdout), "the runner reads the clone, which holds the tip")
}

func TestOwnReads_RawChangeShowsARenameAsADeleteAndAnAdd(t *testing.T) {
	t.Parallel()

	r := newCloneRig(t)
	require.NoError(t, os.WriteFile(filepath.Join(r.remote, "old.txt"), []byte("one\ntwo\nthree\nfour\n"), 0o600))
	git(t, r.remote, "add", "old.txt")
	git(t, r.remote, "commit", "-q", "-m", "old")
	r.cloned(t)
	tip := out(t, r.remote, "rev-parse", "main")

	git(t, r.remote, "checkout", "-q", "-b", "feat")
	git(t, r.remote, "mv", "old.txt", "moved.txt")
	git(t, r.remote, "commit", "-q", "-m", "move")
	head := out(t, r.remote, "rev-parse", "HEAD")

	reads := ownReads(r)
	runner, err := reads.Read(t.Context(), tip, head)
	require.NoError(t, err)

	raw, err := reads.RawChange(t.Context(), runner, tip, head)
	require.NoError(t, err)
	assert.Contains(t, raw, "D\x00old.txt\x00", "the old path shows as a delete")
	assert.Contains(t, raw, "A\x00moved.txt\x00", "the new path shows as an add")
}
