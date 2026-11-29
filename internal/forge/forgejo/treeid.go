package forgejo

import (
	"context"
	"encoding/hex"
	"os"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/proc"
)

// rawIDLength is the length of an object id in the tree object of git, in bytes.
const rawIDLength = 20

// order is the key that git sorts the entries of a tree by: the name, and a folder sorts as if its name ended in a slash.
func (e treeEntry) order() string {
	if e.Type == treeKind {
		return e.Path + "/"
	}

	return e.Path
}

// treeBody is the body of the tree object of git for the entries of one folder: for each entry in git order, its mode with no leading zero, a space,
// its name, a zero byte and its raw object id.
func treeBody(entries []treeEntry) (string, error) {
	sorted := slices.Clone(entries)
	slices.SortFunc(sorted, func(a, b treeEntry) int { return strings.Compare(a.order(), b.order()) })

	var body strings.Builder

	for _, entry := range sorted {
		raw, err := hex.DecodeString(entry.SHA)
		if err != nil || len(raw) != rawIDLength {
			return "", forge.Refuse("cannot read a tree: the entry %q has the id %q, which is not an object id", entry.Path, entry.SHA)
		}

		body.WriteString(strings.TrimLeft(entry.Mode, "0") + " " + entry.Path + "\x00" + string(raw))
	}

	return body.String(), nil
}

// hashTree returns the id that git gives the tree of the commit whose top entries are entries. Git itself hashes the body, so the id is the one that git makes.
func hashTree(ctx context.Context, commit string, entries []treeEntry) (string, error) {
	body, err := treeBody(entries)
	if err != nil {
		return "", err
	}

	runner := proc.NewExecRunner("git", os.TempDir())
	runner.Stdin = body
	runner.Env = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}

	result := runner.Run(ctx, []string{"hash-object", "-t", treeKind, "--stdin"})
	id := strings.TrimSpace(result.Stdout)

	if result.SetupErr != nil || result.ExitCode != 0 || !isID(id) {
		return "", forge.Refuse("cannot make the tree id of commit %s: git hash-object gave exit code %d and %q. %s", commit, result.ExitCode, id, strings.TrimSpace(result.Stderr))
	}

	return id, nil
}
