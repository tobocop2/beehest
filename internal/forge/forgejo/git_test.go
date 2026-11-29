//go:build forgejolive

package forgejo

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// clone is a local clone of a repository of the instance. It pushes as one account, with the environment that the engine gives a git call of that role.
type clone struct {
	dir string
	env []string
}

// gitEnv is the environment of a git call as one account: the credential helper of the engine, the certificate of the instance and a name for the commits.
func (in *liveHost) gitEnv(t *testing.T, who string) []string {
	t.Helper()

	return gitexec.RoleEnv(in.tokens[who], in.host, map[string]string{"PATH": os.Getenv("PATH"), "HOME": t.TempDir()},
		"GIT_SSL_CAINFO="+in.ca, "GIT_AUTHOR_NAME="+who, "GIT_AUTHOR_EMAIL="+who+"@example.invalid", "GIT_COMMITTER_NAME="+who, "GIT_COMMITTER_EMAIL="+who+"@example.invalid")
}

// cloneOf clones a repository as an account.
func cloneOf(t *testing.T, in *liveHost, repo, who string) *clone {
	t.Helper()

	c := &clone{dir: t.TempDir(), env: in.gitEnv(t, who)}

	_, err := c.run(t, "", "clone", in.address+"/"+repo+".git", c.dir)
	require.NoError(t, err)

	return c
}

// run runs git in the clone and returns what it printed. An error holds what git said.
func (c *clone) run(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()

	var out, errs bytes.Buffer

	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	if dir == "" {
		cmd.Dir = os.TempDir()
	}

	cmd.Env, cmd.Stdout, cmd.Stderr = c.env, &out, &errs

	if err := cmd.Run(); err != nil {
		return "", &gitError{args: args, said: errs.String(), cause: err}
	}

	return strings.TrimSpace(out.String()), nil
}

// gitError is a git call that failed, with what it said.
type gitError struct {
	args  []string
	said  string
	cause error
}

func (e *gitError) Error() string {
	return "git " + strings.Join(e.args, " ") + ": " + e.cause.Error() + ": " + e.said
}

func (e *gitError) Unwrap() error { return e.cause }

// git runs git in the clone and fails the test when git fails.
func (c *clone) git(t *testing.T, args ...string) string {
	t.Helper()

	out, err := c.run(t, c.dir, args...)
	require.NoError(t, err)

	return out
}

// commit writes files and makes one commit of them on the checked-out branch.
func (c *clone) commit(t *testing.T, files map[string]string) {
	t.Helper()

	for name, text := range files {
		require.NoError(t, os.WriteFile(filepath.Join(c.dir, name), []byte(text), 0o600))
	}

	for name := range files {
		c.git(t, "add", "--", name)
	}

	c.git(t, "commit", "-m", "Change "+strconv.Itoa(len(files))+" files")
}

// pushBranch makes the branch from the remote branch from, adds one commit for each map of files, pushes it and returns its tip.
func (c *clone) pushBranch(t *testing.T, branch, from string, commits ...map[string]string) string {
	t.Helper()

	c.git(t, "fetch", "origin")
	c.git(t, "checkout", "-B", branch, "origin/"+from)

	for _, files := range commits {
		c.commit(t, files)
	}

	c.git(t, "push", "origin", branch)

	return c.git(t, "rev-parse", "HEAD")
}

func TestLive_PushAtExpectedHead(t *testing.T) {
	w := seed(t)
	tip := w.fx.Tip

	c := w.clone
	c.git(t, "checkout", "feature")
	c.commit(t, map[string]string{"f.txt": "f\n"})

	_, err := c.run(t, c.dir, "push", "--force-with-lease=feature:"+tip, "origin", "feature")
	require.NoError(t, err, "a push that expects the head that the branch has")

	moved := c.git(t, "rev-parse", "HEAD")
	require.NotEqual(t, tip, moved)

	c.commit(t, map[string]string{"g.txt": "g\n"})

	_, err = c.run(t, c.dir, "push", "--force-with-lease=feature:"+tip, "origin", "feature")
	require.Error(t, err, "a push that expects an older head is refused")

	got, found, err := w.in.forgeOf(t, w.repo, liveWriter).BranchRef(t.Context(), "feature")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, moved, got, "the refused push left the branch where it was")
}

func TestLive_CompareMatchesGit(t *testing.T) {
	w := seed(t)
	c := w.clone
	f := w.in.forgeOf(t, w.repo, liveWriter)

	c.pushBranch(t, "same", "main")
	c.pushBranch(t, "main", "main", map[string]string{"m.txt": "m\n"})
	c.git(t, "fetch", "origin")

	for _, branch := range []string{"feature", "same", "main", "plain"} {
		tip := c.git(t, "rev-parse", "origin/"+branch)
		ahead, behind := c.count(t, tip+"..origin/main"), c.count(t, "origin/main.."+tip)

		got, err := f.Compare(t.Context(), tip, "main")
		require.NoError(t, err, branch)
		assert.Equal(t, model.Comparison{Status: statusOf(ahead, behind), AheadBy: ahead, BehindBy: behind}, got, branch)
	}
}

// count is what git counts for a range of commits.
func (c *clone) count(t *testing.T, span string) int {
	t.Helper()

	n, err := strconv.Atoi(c.git(t, "rev-list", "--count", span))
	require.NoError(t, err)

	return n
}

// statusOf names a comparison the way the contract does, from the two counts that git gave.
func statusOf(ahead, behind int) string {
	switch {
	case ahead == 0 && behind == 0:
		return "identical"
	case behind == 0:
		return "ahead"
	case ahead == 0:
		return "behind"
	default:
		return "diverged"
	}
}

func TestLive_TreeBlobsMatchGit(t *testing.T) {
	w := seed(t)
	f := w.in.forgeOf(t, w.repo, liveWriter)
	tip := w.fx.Tip

	tree, err := f.CommitTree(t.Context(), tip)
	require.NoError(t, err)
	assert.Equal(t, w.clone.git(t, "rev-parse", tip+"^{tree}"), tree, "the commit is "+tip)

	// The answers that the adapter read, for the log of the run.
	t.Logf("commit answer: %.700s", w.in.must(t, liveWriter, http.MethodGet, "/repos/"+w.repo+"/git/commits/"+tip, nil))
	t.Logf("tree answer of the commit: %.500s", w.in.must(t, liveWriter, http.MethodGet, "/repos/"+w.repo+"/git/trees/"+tip, nil))

	got, err := f.TreeBlobs(t.Context(), tree)
	require.NoError(t, err)

	want := map[string]string{}

	for _, line := range strings.Split(w.clone.git(t, "ls-tree", "-r", tip), "\n") {
		meta, path, found := strings.Cut(line, "\t")
		require.True(t, found, line)

		fields := strings.Fields(meta)
		require.Len(t, fields, 3, line)

		want[path] = fields[0] + " " + fields[2]
	}

	assert.Equal(t, want, got)
}
