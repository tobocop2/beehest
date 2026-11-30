package forgejo

import (
	"context"
	"net/url"
	"strconv"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// compareAnswer is the comparison read. TotalCommits counts the commits that the second name holds and the first lacks.
type compareAnswer struct {
	TotalCommits *int `json:"total_commits"`
}

// treeKind is the type of a tree entry that is a folder.
const treeKind = "tree"

// treeEntry is one entry of a tree: a file, a folder or a submodule.
type treeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

// treeAnswer is one page of the tree read. Truncated is true when more pages follow.
type treeAnswer struct {
	Truncated bool        `json:"truncated"`
	Tree      []treeEntry `json:"tree"`
}

// isID is true for a full object id: 40 lower-case hexadecimal digits. A name that is not one never reaches a URL.
func isID(name string) bool { return commitID.MatchString(name) }

// Compare reads how the instance compares commit with base, from two calls: the commits that base holds and commit lacks, and the commits that commit holds and base lacks.
// The status is ahead, behind, identical or diverged, from the two counts.
func (f *Forge) Compare(ctx context.Context, commit, base string) (model.Comparison, error) {
	if !isID(commit) {
		return model.Comparison{}, forge.Refuse("%q is not a full commit id", commit)
	}

	ahead, err := f.countBetween(ctx, commit, base)
	if err != nil {
		return model.Comparison{}, err
	}

	behind, err := f.countBetween(ctx, base, commit)
	if err != nil {
		return model.Comparison{}, err
	}

	return model.Comparison{Status: comparisonStatus(ahead, behind), AheadBy: ahead, BehindBy: behind}, nil
}

// countBetween is the number of commits that to holds and from lacks.
func (f *Forge) countBetween(ctx context.Context, from, to string) (int, error) {
	var answer compareAnswer

	query := url.Values{"files": {"false"}, "verification": {"false"}}
	if err := getJSON(ctx, f, f.repoPath("compare/"+escapePath(from)+"..."+escapePath(to)), query, "the comparison of "+from+" with "+to, &answer); err != nil {
		return 0, err
	}

	if answer.TotalCommits == nil || *answer.TotalCommits < 0 {
		return 0, forge.Refuse("cannot compare %s with %s: the answer holds no count of commits", from, to)
	}

	return *answer.TotalCommits, nil
}

// comparisonStatus names how two counts stand: the status of a commit against a base that is ahead of it by ahead and behind it by behind.
func comparisonStatus(ahead, behind int) string {
	switch {
	case ahead > 0 && behind > 0:
		return "diverged"
	case ahead > 0:
		return "ahead"
	case behind > 0:
		return "behind"
	default:
		return "identical"
	}
}

// CommitTree returns the tree id of a commit, the id that git gives it. The commit read of the instance holds the id of the commit where the tree id belongs,
// and so does the tree read of a commit. So the id is the hash that git makes of the entries of the top folder, which the tree read of the commit lists.
func (f *Forge) CommitTree(ctx context.Context, commit string) (string, error) {
	if !isID(commit) {
		return "", forge.Refuse("%q is not a full commit id", commit)
	}

	entries, err := f.readTree(ctx, commit, false)
	if err != nil {
		return "", err
	}

	return hashTree(ctx, commit, entries)
}

// TreeBlobs returns every file of a tree: its path, and its mode and the id of its content joined by a space. A folder is not listed.
// The pages of the answer are joined. A tree of more than maxPages pages is refused.
func (f *Forge) TreeBlobs(ctx context.Context, tree string) (map[string]string, error) {
	if !isID(tree) {
		return nil, forge.Refuse("%q is not a full tree id", tree)
	}

	entries, err := f.readTree(ctx, tree, true)
	if err != nil {
		return nil, err
	}

	files := map[string]string{}

	for _, entry := range entries {
		if entry.Type != treeKind {
			files[entry.Path] = entry.Mode + " " + entry.SHA
		}
	}

	return files, nil
}

// treePage reads one page of a tree or of a commit.
func (f *Forge) treePage(ctx context.Context, tree string, page int, recursive bool) (treeAnswer, error) {
	query := url.Values{"recursive": {strconv.FormatBool(recursive)}, "page": {strconv.Itoa(page)}, "per_page": {"1000"}}

	var answer treeAnswer

	err := getJSON(ctx, f, f.repoPath("git/trees/"+tree), query, "the tree "+tree, &answer)

	return answer, err
}

// readTree reads the entries of a tree or of a commit, with the entries below its folders when recursive is true. The pages of the answer are joined.
// A page with no entry that says more follow is an error, and so is a tree of more than maxPages pages.
func (f *Forge) readTree(ctx context.Context, tree string, recursive bool) ([]treeEntry, error) {
	var entries []treeEntry

	for page := 1; page <= maxPages; page++ {
		answer, err := f.treePage(ctx, tree, page, recursive)
		if err != nil {
			return nil, err
		}

		entries = append(entries, answer.Tree...)

		if !answer.Truncated {
			return entries, nil
		}

		if len(answer.Tree) == 0 {
			return nil, forge.Refuse("cannot read the tree %s: a page with no entry says that more follow", tree)
		}
	}

	return nil, forge.Refusal("cannot read the tree "+tree, model.ErrMorePages)
}
