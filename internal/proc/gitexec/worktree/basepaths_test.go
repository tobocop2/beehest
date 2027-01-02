package worktree_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// joinRig is an item whose worktree holds one commit on the base older, and a remote whose base moved to newer. agentBase is the ref by which the agent reads the base.
type joinRig struct {
	*laneRig
	pusher              worktree.Pusher
	dir                 string
	older, start, newer string
}

const (
	agentBase = "refs/agent/main"
	heldBase  = "refs/remotes/origin/main"

	absentCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// write commits the files to the branch that dir has checked out and returns the commit. An empty text removes the file.
func write(t *testing.T, dir, message string, files map[string]string) string {
	t.Helper()

	for name, text := range files {
		if text == "" {
			git(t, dir, "rm", "-q", name)

			continue
		}

		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
		git(t, dir, "add", name)
	}

	git(t, dir, "commit", "-q", "-m", message)

	return out(t, dir, "rev-parse", "HEAD")
}

func newJoinRig(t *testing.T) *joinRig {
	t.Helper()

	r := &joinRig{laneRig: newLaneRig(t)}
	r.older = write(t, r.remote, "the old base", map[string]string{"lib.txt": "one\n", "old.txt": "a file that the base renames\n", "kept.txt": "kept\n"})

	dir, err := r.lanes.Ensure(t.Context(), "p", "bb-1", "", "")
	require.NoError(t, err)

	r.dir = dir
	r.start = write(t, dir, "the work", map[string]string{"own.txt": "own\n"})
	r.newer = write(t, r.remote, "the new base", map[string]string{"lib.txt": "two\n", "old.txt": "", "moved.txt": "a file that the base renames\n", "new.txt": "new\n"})
	r.pusher = worktree.Pusher{
		Clones:   r.clones,
		Enforcer: func(string) (string, error) { return "fake", nil },
		Program:  func(string, string) (string, error) { return uploadPack, nil },
		Lane:     worktree.LaneOf,
	}

	r.agentFetches(t)

	return r
}

// agentFetches brings the new base into the lane by a ref of the agent, so the engine does not know that base yet.
func (r *joinRig) agentFetches(t *testing.T) {
	t.Helper()
	git(t, r.dir, "fetch", "-q", r.remote, "+main:"+agentBase)
}

func (r *joinRig) head(t *testing.T) string {
	t.Helper()

	return out(t, r.dir, "rev-parse", "HEAD")
}

// fromBase asks which of the names came with the base between the start and the head of the worktree.
func (r *joinRig) fromBase(t *testing.T, names ...string) ([]string, error) {
	t.Helper()

	return r.pusher.FromBase(t.Context(), "p", "bb-1", "", r.start, r.head(t), names)
}

func TestPusher_FromBaseNamesTheFilesThatAJoinOfTheNewBaseBrought(t *testing.T) {
	t.Parallel()

	for name, join := range map[string][]string{
		"a rebase": {"rebase", "-q", agentBase},
		"a merge":  {"merge", "-q", "--no-edit", agentBase},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newJoinRig(t)
			git(t, r.dir, join...)

			came, err := r.fromBase(t, "lib.txt", "moved.txt", "new.txt", "old.txt", "own.txt", "kept.txt")

			require.NoError(t, err)
			assert.Equal(t, []string{"lib.txt", "moved.txt", "new.txt", "old.txt"}, came)
			assert.Equal(t, r.newer, out(t, r.push, "rev-parse", heldBase), "the engine fetched the base that it did not know")
			assert.Equal(t, r.older, out(t, r.dir, "rev-parse", heldBase), "the ref of the lane stays")
		})
	}
}

func TestPusher_FromBaseFetchesNothingWhenTheKnownBaseExplainsEachName(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	require.NoError(t, r.lanes.Refresh(t.Context(), "p", "bb-1", ""))
	git(t, r.dir, "merge", "-q", "--no-edit", heldBase)
	// A fetch from here on fails, so a nil error shows that none ran.
	require.NoError(t, os.RemoveAll(r.remote))

	came, err := r.fromBase(t, "lib.txt", "new.txt")

	require.NoError(t, err)
	assert.Equal(t, []string{"lib.txt", "new.txt"}, came)
}

func TestPusher_FromBaseReadsTheBaseThatTheCallNames(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	git(t, r.remote, "checkout", "-q", "-b", "feature", r.older)
	write(t, r.remote, "the feature base", map[string]string{"feature.txt": "feature\n"})
	git(t, r.dir, "fetch", "-q", r.remote, "feature")
	git(t, r.dir, "merge", "-q", "--no-edit", "FETCH_HEAD")

	came, err := r.pusher.FromBase(t.Context(), "p", "bb-1", "feature", r.start, r.head(t), []string{"feature.txt"})
	require.NoError(t, err)
	assert.Equal(t, []string{"feature.txt"}, came)

	came, err = r.fromBase(t, "feature.txt")
	require.NoError(t, err)
	assert.Empty(t, came, "the base branch of the project does not hold the file")
}

func TestPusher_FromBaseNamesNoFileThatTheAgentChanged(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		agent func(t *testing.T, r *joinRig)
		want  []string
	}{
		"a commit after a rebase": {want: []string{"new.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "rebase", "-q", agentBase)
			write(t, r.dir, "more", map[string]string{"lib.txt": "agent\n"})
		}},
		"a change inside the merge commit": {want: []string{"new.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "merge", "-q", "--no-commit", agentBase)
			write(t, r.dir, "Merge the base", map[string]string{"lib.txt": "agent\n"})
		}},
		"a commit with the text and the author of the base commit": {agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "checkout", "-q", r.older)
			write(t, r.dir, "x", map[string]string{"lib.txt": "agent\n", "new.txt": "new\n"})
			git(t, r.dir, "commit", "-q", "--amend", "-C", agentBase)
			git(t, r.dir, "cherry-pick", r.start)
		}},
		"the ref of the base in the lane moved to a commit of the agent": {agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			write(t, r.dir, "more", map[string]string{"lib.txt": "agent\n", "new.txt": "agent\n"})
			git(t, r.dir, "update-ref", heldBase, "HEAD")
		}},
		"a graft that puts a commit of the agent in the history of the base": {agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "checkout", "-q", r.older)
			fake := write(t, r.dir, "fake", map[string]string{"lib.txt": "agent\n", "new.txt": "agent\n"})
			git(t, r.dir, "cherry-pick", r.start)

			lane := worktree.LaneOf(r.clone, "bb-1")
			require.NoError(t, os.MkdirAll(filepath.Join(lane, ".git", "info"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(lane, ".git", "info", "grafts"), []byte(r.newer+" "+fake+"\n"), 0o600))
			require.Equal(t, fake, out(t, r.dir, "merge-base", "HEAD", agentBase), "control: git in the lane believes the graft")
		}},
		"no join of the base": {agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			write(t, r.dir, "the same text as the base", map[string]string{"lib.txt": "two\n", "new.txt": "new\n"})
		}},
		"a history with no commit of the base": {agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "checkout", "-q", "--orphan", "other")
			write(t, r.dir, "all new", map[string]string{"lib.txt": "two\n", "new.txt": "new\n"})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newJoinRig(t)
			c.agent(t, r)

			came, err := r.fromBase(t, "lib.txt", "new.txt")

			require.NoError(t, err)
			assert.Equal(t, c.want, append([]string(nil), came...))
		})
	}
}

func TestPusher_FromBaseNamesNoFileThatWentBackToAnOlderBase(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	git(t, r.dir, "rebase", "-q", agentBase)
	newStart := r.head(t)
	git(t, r.dir, "checkout", "-q", r.start)

	came, err := r.pusher.FromBase(t.Context(), "p", "bb-1", "", newStart, r.head(t), []string{"lib.txt", "new.txt"})

	require.NoError(t, err)
	assert.Empty(t, came)
}

func TestPusher_FromBaseNamesNoFileThatTheItemHeldWithAChangeOfItsOwn(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	r.start = write(t, r.dir, "a change of the item", map[string]string{"lib.txt": "item\n"})
	git(t, r.dir, "merge", "-q", "--no-edit", "-X", "theirs", agentBase)
	require.Equal(t, "two", out(t, r.dir, "show", "HEAD:lib.txt"), "control: the agent took the file of the base")

	came, err := r.fromBase(t, "lib.txt", "new.txt")

	require.NoError(t, err)
	assert.Equal(t, []string{"new.txt"}, came)
}

func TestPusher_FromBaseNamesNoFileWhenTheHeadJoinsTwoLinesOfTheBase(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	git(t, r.remote, "checkout", "-q", "-b", "side", r.older)
	side := write(t, r.remote, "a side line", map[string]string{"side.txt": "side\n"})
	git(t, r.remote, "checkout", "-q", "main")
	git(t, r.remote, "merge", "-q", "--no-edit", "side")
	r.agentFetches(t)
	// The head holds both lines and not the merge that joined them, so no one commit is the base that it holds.
	git(t, r.dir, "merge", "-q", "--no-edit", r.newer)
	git(t, r.dir, "merge", "-q", "--no-edit", side)

	came, err := r.fromBase(t, "lib.txt", "side.txt")

	require.NoError(t, err)
	assert.Empty(t, came)
}

func TestPusher_FromBaseWithNoFetchKeepsWhatTheKnownBaseExplains(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	require.NoError(t, r.lanes.Refresh(t.Context(), "p", "bb-1", ""))
	git(t, r.dir, "merge", "-q", "--no-edit", heldBase)
	write(t, r.dir, "more", map[string]string{"lib.txt": "agent\n"})
	require.NoError(t, os.RemoveAll(r.remote))

	came, err := r.fromBase(t, "lib.txt", "new.txt")

	require.ErrorContains(t, err, "git fetch in "+r.push)
	assert.Equal(t, []string{"new.txt"}, came)
}

func TestPusher_FromBaseIsAnErrorWhenItCannotCompare(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		spoil func(r *joinRig)
		item  string
		want  string
	}{
		"no config of the project": {item: "bb-1", want: errNoProject.Error(), spoil: func(r *joinRig) {
			r.pusher.Clones.Project = func(string) (config.Project, error) { return config.Project{}, errNoProject }
		}},
		"no lane": {item: "bb-2", want: worktree.ErrNoCloneToPush.Error(), spoil: func(*joinRig) {}},
		"a start that the lane lacks": {item: "bb-1", want: "copy " + absentCommit + " and ", spoil: func(r *joinRig) { r.start = absentCommit }},
		"no address of the remote": {item: "bb-1", want: errNoForge.Error(), spoil: func(r *joinRig) {
			project := r.project
			project.Source = ""
			r.pusher.Clones.Project = func(string) (config.Project, error) { return project, nil }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newJoinRig(t)
			c.spoil(r)

			came, err := r.pusher.FromBase(t.Context(), "p", c.item, "", r.start, r.head(t), []string{"lib.txt"})

			require.ErrorContains(t, err, c.want)
			assert.Empty(t, came)
		})
	}
}
