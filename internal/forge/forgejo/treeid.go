package forgejo

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
)

// nul ends each entry of the listing that git mktree reads with -z.
const nul = "\x00"

// treeListing is the entries in the format of git ls-tree -z, which git mktree reads: mode, type, id, a tab and the name, each entry ended by a zero byte.
func treeListing(entries []treeEntry) string {
	var listing strings.Builder

	for _, entry := range entries {
		listing.WriteString(entry.Mode + " " + entry.Type + " " + entry.SHA + "\t" + entry.Path + nul)
	}

	return listing.String()
}

// hashTree returns the id that git gives the tree of the commit whose top entries are entries. Git mktree writes the tree in a new bare repository,
// which is removed after.
func hashTree(ctx context.Context, commit string, entries []treeEntry) (string, error) {
	dir, err := os.MkdirTemp("", "beehest-tree-")
	if err != nil {
		return "", forge.Refusal("cannot make the tree id of commit "+commit, err)
	}

	id, err := makeTree(ctx, dir, commit, entries)

	return id, errors.Join(err, os.RemoveAll(dir))
}

// makeTree makes the bare repository dir and writes the tree of entries in it with git mktree. The objects that the entries name need not exist.
func makeTree(ctx context.Context, dir, commit string, entries []treeEntry) (string, error) {
	if _, err := gitIn(ctx, dir, "", commit, "init", "--quiet", "--bare", "--object-format=sha1"); err != nil {
		return "", err
	}

	return gitIn(ctx, dir, treeListing(entries), commit, "mktree", "--missing", "-z")
}

// gitIn runs git in the repository dir, which it names to git, so no repository above dir is read. It returns the trimmed output.
func gitIn(ctx context.Context, dir, stdin, commit string, args ...string) (string, error) {
	runner := gitexec.New(dir, 0)
	runner.Env = []string{"GIT_DIR=" + dir}
	runner.Stdin = stdin

	result := runner.Run(ctx, args)
	if result.SetupErr != nil || result.ExitCode != 0 {
		return "", forge.Refuse("cannot make the tree id of commit %s: git %s gave exit code %d. %s", commit, args[0], result.ExitCode, strings.TrimSpace(result.Stderr))
	}

	return strings.TrimSpace(result.Stdout), nil
}
