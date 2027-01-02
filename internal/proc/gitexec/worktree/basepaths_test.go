package worktree_test

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // the checksum of a commit-graph file is SHA-1
	"encoding/binary"
	"encoding/hex"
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

// committed asks which paths the item changed between the start and the head of the worktree, for the bases or for main.
func (r *joinRig) committed(t *testing.T, bases ...string) ([]string, error) {
	t.Helper()

	if len(bases) == 0 {
		bases = []string{"main"}
	}

	return r.pusher.Committed(t.Context(), "p", "bb-1", bases, r.start, r.head(t))
}

func TestPusher_CommittedNamesNoFileThatAJoinOfTheNewBaseBrought(t *testing.T) {
	t.Parallel()

	for name, join := range map[string][]string{
		"a rebase": {"rebase", "-q", agentBase},
		"a merge":  {"merge", "-q", "--no-edit", agentBase},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newJoinRig(t)
			git(t, r.dir, join...)
			write(t, r.dir, "a fix", map[string]string{"fix.txt": "fix\n"})

			changed, err := r.committed(t)

			require.NoError(t, err)
			assert.Equal(t, []string{"fix.txt"}, changed)
			assert.Equal(t, r.newer, out(t, r.push, "rev-parse", heldBase), "the engine fetched the base that it did not know")
			assert.Equal(t, r.older, out(t, r.dir, "rev-parse", heldBase), "the ref of the lane stays")
		})
	}
}

func TestPusher_CommittedReadsEachBaseThatTheCallNames(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	git(t, r.remote, "checkout", "-q", "-b", "feature", r.older)
	write(t, r.remote, "the feature base", map[string]string{"feature.txt": "feature\n"})
	git(t, r.dir, "fetch", "-q", r.remote, "feature")
	git(t, r.dir, "merge", "-q", "--no-edit", "FETCH_HEAD")

	changed, err := r.committed(t, "feature", "main")
	require.NoError(t, err)
	assert.Empty(t, changed)

	changed, err = r.committed(t, "main")
	require.NoError(t, err)
	assert.Equal(t, []string{"feature.txt"}, changed, "main does not hold the file")
}

func TestPusher_CommittedNamesEachFileThatTheAgentChanged(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		agent func(t *testing.T, r *joinRig)
		want  []string
	}{
		"a commit after a rebase": {want: []string{"lib.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "rebase", "-q", agentBase)
			write(t, r.dir, "more", map[string]string{"lib.txt": "agent\n"})
		}},
		"a change inside the merge commit": {want: []string{"lib.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "merge", "-q", "--no-commit", agentBase)
			write(t, r.dir, "Merge the base", map[string]string{"lib.txt": "agent\n"})
		}},
		"a merge that keeps the old text of each file": {want: []string{"lib.txt", "moved.txt", "new.txt", "old.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "merge", "-q", "-s", "ours", "--no-edit", agentBase)
			require.Empty(t, out(t, r.dir, "diff", "--name-only", r.start, "HEAD"), "control: the head holds the text of the start")
		}},
		"a commit that puts the old text back after a rebase": {want: []string{"lib.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "rebase", "-q", agentBase)
			write(t, r.dir, "back", map[string]string{"lib.txt": "one\n"})
		}},
		"a commit with the text and the author of the base commit": {want: []string{"lib.txt", "new.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "checkout", "-q", r.older)
			write(t, r.dir, "x", map[string]string{"lib.txt": "agent\n", "new.txt": "new\n"})
			git(t, r.dir, "commit", "-q", "--amend", "-C", agentBase)
			git(t, r.dir, "cherry-pick", r.start)
		}},
		"the ref of the base in the lane moved to a commit of the agent": {want: []string{"lib.txt", "new.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			write(t, r.dir, "more", map[string]string{"lib.txt": "agent\n", "new.txt": "agent\n"})
			git(t, r.dir, "update-ref", heldBase, "HEAD")
		}},
		"a graft that puts a commit of the agent in the history of the base": {want: []string{"lib.txt", "new.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "checkout", "-q", r.older)
			fake := write(t, r.dir, "fake", map[string]string{"lib.txt": "agent\n", "new.txt": "agent\n"})
			git(t, r.dir, "cherry-pick", r.start)

			info := filepath.Join(worktree.LaneOf(r.clone, "bb-1"), ".git", "info")
			require.NoError(t, os.MkdirAll(info, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(info, "grafts"), []byte(r.newer+" "+fake+"\n"), 0o600))
			require.Equal(t, fake, out(t, r.dir, "merge-base", "HEAD", agentBase), "control: git in the lane believes the graft")
		}},
		"a commit-graph file that gives the head the tree of the start": {want: []string{"lib.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			write(t, r.dir, "a change", map[string]string{"lib.txt": "agent\n"})
			git(t, r.dir, "commit", "-q", "--allow-empty", "-m", "an empty commit")
			r.forgeTree(t, r.head(t), out(t, r.dir, "rev-parse", r.start+"^{tree}"))
			require.Empty(t, out(t, r.dir, "diff", "--name-only", r.start, r.head(t)), "control: git in the lane believes the file")
		}},
		"a submodule whose settings hide it": {want: []string{".gitmodules", "vendor"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(r.dir, ".gitmodules"), []byte("[submodule \"x\"]\n\tpath = vendor\n\turl = ./x\n\tignore = all\n"), 0o600))
			git(t, r.dir, "add", ".gitmodules")
			git(t, r.dir, "update-index", "--add", "--cacheinfo", "160000,"+r.older+",vendor")
			git(t, r.dir, "commit", "-q", "-m", "a submodule")
			require.Equal(t, ".gitmodules", out(t, r.dir, "diff", "--name-only", r.start, "HEAD"), "control: git in the lane hides the submodule")
		}},
		"the text of the base with no join of the base": {want: []string{"lib.txt", "new.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			write(t, r.dir, "the same text as the base", map[string]string{"lib.txt": "two\n", "new.txt": "new\n"})
		}},
		"a history with no commit of the base": {want: []string{"lib.txt", "new.txt"}, agent: func(t *testing.T, r *joinRig) {
			t.Helper()
			git(t, r.dir, "checkout", "-q", "--orphan", "other")
			write(t, r.dir, "all new", map[string]string{"lib.txt": "two\n", "new.txt": "new\n"})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newJoinRig(t)
			c.agent(t, r)

			changed, err := r.committed(t)

			require.NoError(t, err)
			assert.Equal(t, c.want, changed)
		})
	}
}

// forgeTree writes a commit-graph file into the lane that names tree as the tree of commit.
func (r *joinRig) forgeTree(t *testing.T, commit, tree string) {
	t.Helper()
	git(t, r.dir, "commit-graph", "write", "--reachable")

	path := filepath.Join(worktree.LaneOf(r.clone, "bb-1"), ".git", "objects", "info", "commit-graph")
	graph, err := os.ReadFile(path) //nolint:gosec // a test reads the file that it made
	require.NoError(t, err)

	// The header has 8 bytes. Each row of the chunk table after it has 4 bytes of name and 8 bytes of offset.
	chunk := func(name string) int {
		return int(binary.BigEndian.Uint64(graph[8+bytes.Index(graph[8:], []byte(name))+4:])) //nolint:gosec // an offset in a small file
	}

	id, err := hex.DecodeString(commit)
	require.NoError(t, err)
	root, err := hex.DecodeString(tree)
	require.NoError(t, err)

	// OIDL lists the commits in order. CDAT has 36 bytes for each one in the same order, and the tree is first.
	row := bytes.Index(graph[chunk("OIDL"):], id) / sha1.Size
	copy(graph[chunk("CDAT")+row*36:], root)

	sum := sha1.Sum(graph[:len(graph)-sha1.Size]) //nolint:gosec // the checksum of the file
	copy(graph[len(graph)-sha1.Size:], sum[:])
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.WriteFile(path, graph, 0o600))
}

func TestPusher_CommittedNamesAFileThatTheLaneHidesInTheTreeOfItsFolder(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	require.NoError(t, os.Mkdir(filepath.Join(r.dir, "docs"), 0o700))
	r.start = write(t, r.dir, "the start", map[string]string{"docs/guard.txt": "guard\n", "docs/other.txt": "other\n"})
	_, err := r.committed(t)
	require.NoError(t, err, "the push repository holds the start")

	object := func(id string) string {
		return filepath.Join(worktree.LaneOf(r.clone, "bb-1"), ".git", "objects", id[:2], id[2:])
	}
	docs := object(out(t, r.dir, "rev-parse", "HEAD:docs"))

	git(t, r.dir, "rm", "-q", "docs/guard.txt")
	without, err := os.ReadFile(object(out(t, r.dir, "rev-parse", out(t, r.dir, "write-tree")+":docs")))
	require.NoError(t, err)
	require.NoError(t, os.Remove(docs))
	require.NoError(t, os.WriteFile(docs, without, 0o600))

	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "fix.txt"), []byte("fix\n"), 0o600))
	git(t, r.dir, "add", "fix.txt")
	require.Equal(t, "fix.txt", out(t, r.dir, "diff", "--name-only", "HEAD"), "control: git in the lane does not list the removed file")
	git(t, r.dir, "commit", "-q", "-m", "a commit of one path", "--only", "fix.txt")

	changed, err := r.committed(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"docs/guard.txt", "fix.txt"}, changed)
}

func TestPusher_CommittedNamesEachFileThatWentBackToAnOlderBase(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	work := r.start
	git(t, r.dir, "rebase", "-q", agentBase)
	r.start = r.head(t)
	git(t, r.dir, "checkout", "-q", work)

	changed, err := r.committed(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"lib.txt", "moved.txt", "new.txt", "old.txt"}, changed)
}

func TestPusher_CommittedNamesAFileThatTheItemAndTheBaseBothChanged(t *testing.T) {
	t.Parallel()

	for side, text := range map[string]string{"theirs": "two", "ours": "item"} {
		t.Run(side, func(t *testing.T) {
			t.Parallel()

			r := newJoinRig(t)
			r.start = write(t, r.dir, "a change of the item", map[string]string{"lib.txt": "item\n"})
			git(t, r.dir, "merge", "-q", "--no-edit", "-X", side, agentBase)
			require.Equal(t, text, out(t, r.dir, "show", "HEAD:lib.txt"), "control: the side that the agent took")

			changed, err := r.committed(t)

			require.NoError(t, err)
			assert.Equal(t, []string{"lib.txt"}, changed)
		})
	}
}

func TestPusher_CommittedKeepsAnEarlierChangeOfTheItemOut(t *testing.T) {
	t.Parallel()

	r := newJoinRig(t)
	r.start = write(t, r.dir, "a change of the item", map[string]string{"kept.txt": "item\n"})
	git(t, r.dir, "merge", "-q", "--no-edit", agentBase)

	changed, err := r.committed(t)

	require.NoError(t, err)
	assert.Empty(t, changed, "the base did not change kept.txt, so the agent dropped nothing")
}

func TestPusher_CommittedIsAnErrorWhenTheHeadJoinsTwoLinesOfTheBase(t *testing.T) {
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

	changed, err := r.committed(t)

	require.ErrorIs(t, err, worktree.ErrNoOneBase)
	assert.Empty(t, changed)
}

func TestPusher_CommittedIsAnErrorWhenItCannotCompare(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		spoil func(t *testing.T, r *joinRig)
		item  string
		want  string
	}{
		"no config of the project": {item: "bb-1", want: errNoProject.Error(), spoil: func(_ *testing.T, r *joinRig) {
			r.pusher.Clones.Project = func(string) (config.Project, error) { return config.Project{}, errNoProject }
		}},
		"no lane":                     {item: "bb-2", want: worktree.ErrNoCloneToPush.Error(), spoil: func(*testing.T, *joinRig) {}},
		"a start that the lane lacks": {item: "bb-1", want: "copy " + absentCommit + " and ", spoil: func(_ *testing.T, r *joinRig) { r.start = absentCommit }},
		"no address of the remote": {item: "bb-1", want: errNoForge.Error(), spoil: func(_ *testing.T, r *joinRig) {
			project := r.project
			project.Source = ""
			r.pusher.Clones.Project = func(string) (config.Project, error) { return project, nil }
		}},
		"no answer of the remote": {item: "bb-1", want: "git fetch in ", spoil: func(t *testing.T, r *joinRig) {
			t.Helper()
			require.NoError(t, os.RemoveAll(r.remote))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newJoinRig(t)
			c.spoil(t, r)

			changed, err := r.pusher.Committed(t.Context(), "p", c.item, []string{"main"}, r.start, r.head(t))

			require.ErrorContains(t, err, c.want)
			assert.Empty(t, changed)
		})
	}
}
