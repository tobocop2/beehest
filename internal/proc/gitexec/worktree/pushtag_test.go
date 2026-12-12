package worktree_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// remoteTags returns the tag refs of the remote of the rig, one for each line, with the commit that each holds.
func remoteTags(t *testing.T, r *pushRig) string {
	t.Helper()

	return out(t, r.remote, "for-each-ref", "--format=%(refname) %(objectname)", "refs/tags")
}

func TestPusher_PushTagLandsANewTag(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)

	require.NoError(t, r.pusher.PushTag(t.Context(), "p", "fix-7", "v1", r.head))

	assert.Equal(t, "refs/tags/v1 "+r.head, remoteTags(t, r), "the tag lands at the head, as a lightweight tag")
	assert.Equal(t, "commit", out(t, r.remote, "cat-file", "-t", "refs/tags/v1"), "the tag holds the commit and no tag object")
	assert.Equal(t, "main", out(t, r.remote, "for-each-ref", "--format=%(refname:short)", "refs/heads"), "no branch was written")
	assert.Equal(t, []string{"p"}, r.held, "the copy of the head runs under the lock of the clone")
}

func TestPusher_PushTagAgainAtTheSameCommitPasses(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)
	require.NoError(t, r.pusher.PushTag(t.Context(), "p", "fix-7", "v1", r.head))

	require.NoError(t, r.pusher.PushTag(t.Context(), "p", "fix-7", "v1", r.head), "a replay after the push landed passes")
	assert.Equal(t, "refs/tags/v1 "+r.head, remoteTags(t, r))
}

func TestPusher_PushTagAtAnotherCommitIsRefusedAndTheRemoteKeepsItsTag(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)
	require.NoError(t, r.pusher.PushTag(t.Context(), "p", "fix-7", "v1", r.head))

	git(t, r.lane, "commit", "-q", "--allow-empty", "-m", "two")
	second := out(t, r.lane, "rev-parse", "HEAD")

	err := r.pusher.PushTag(t.Context(), "p", "fix-7", "v1", second)

	require.ErrorContains(t, err, "push "+second+" to the tag v1")
	require.ErrorContains(t, err, "git exited with code")
	require.ErrorContains(t, err, "A tag never moves: push another tag")
	assert.Equal(t, "refs/tags/v1 "+r.head, remoteTags(t, r), "the tag stays at the commit that it held")
}

func TestPushTagArgs_NeverCarryAForceNorALeaseNorAPlus(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"push", "--no-verify", "/r", "abc:refs/tags/v1"}, worktree.PushTagArgs("/r", "v1", "abc"))

	for _, tag := range []string{"v1", "+v1", "--force", "a/b"} {
		for _, arg := range worktree.PushTagArgs("/r", tag, "abc") {
			assert.NotContains(t, arg, "force-with-lease", tag)
			assert.NotEqual(t, "--force", arg, tag)
			assert.NotEqual(t, "-f", arg, tag)
			assert.False(t, strings.HasPrefix(arg, "+"), "no refspec forces the update: %q for %q", arg, tag)
		}
	}
}

func TestPusher_PushTagRefusesAHeadThePushRepositoryLacks(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)
	missing := strings.Repeat("a", 40)

	err := r.pusher.PushTag(t.Context(), "p", "fix-7", "v1", missing)

	require.ErrorContains(t, err, "push "+missing+" to the tag v1 for item fix-7")
	require.ErrorContains(t, err, "copy "+missing+" from the clone")
	assert.Empty(t, remoteTags(t, r), "the remote has no tag")
}

func TestPusher_PushTagRefusesAHostileTagName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"", "a..b", "a b", "a:b", "a*", "a?", "a[b", ".a", "a.", "a.lock", "a@{b", "x//y", "/a", "a/", "^a", "~a", "a~1"} {
		r := newPushRig(t)

		err := r.pusher.PushTag(t.Context(), "p", "fix-7", name, r.head)

		require.Error(t, err, "name [%s]", name)
		assert.Empty(t, remoteTags(t, r), "name [%s] wrote no tag", name)
		assert.Equal(t, "main", out(t, r.remote, "for-each-ref", "--format=%(refname:short)", "refs/heads"), "name [%s] wrote no branch", name)
	}

	for _, name := range []string{"refs/heads/main", "HEAD", "-a", "--delete", "+a"} {
		r := newPushRig(t)

		require.NoError(t, r.pusher.PushTag(t.Context(), "p", "fix-7", name, r.head), "name [%s]", name)
		assert.Equal(t, "refs/tags/"+name+" "+r.head, remoteTags(t, r), "name [%s] is a tag under refs/tags and nothing else", name)
		assert.Equal(t, "main", out(t, r.remote, "for-each-ref", "--format=%(refname:short)", "refs/heads"), "name [%s] wrote no branch", name)
	}
}

func TestPusher_PushTagLeavesTheBranchesOfThePushRepositoryAlone(t *testing.T) {
	t.Parallel()

	r := newPushRig(t)

	require.NoError(t, r.pusher.PushTag(t.Context(), "p", "fix-7", "v1", r.head))

	_, dir := worktree.PushRepository(r.repos, "p")

	assert.Empty(t, out(t, dir, "for-each-ref", "refs/heads"), "the copy of the head wrote no branch of the push repository")
	assert.Equal(t, "refs/tags/v1 "+r.head, out(t, dir, "for-each-ref", "--format=%(refname) %(objectname)", "refs/tags"), "the copy wrote the tag")
}
