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

// commitAnswer is the commit read: the tree of the commit.
type commitAnswer struct {
	Commit struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	} `json:"commit"`
}

// treeAnswer is one page of the tree read. Truncated is true when more pages follow.
type treeAnswer struct {
	Truncated bool `json:"truncated"`
	Tree      []struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
		Type string `json:"type"`
		SHA  string `json:"sha"`
	} `json:"tree"`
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

// CommitTree returns the tree id of a commit.
func (f *Forge) CommitTree(ctx context.Context, commit string) (string, error) {
	if !isID(commit) {
		return "", forge.Refuse("%q is not a full commit id", commit)
	}

	var answer commitAnswer
	if err := getJSON(ctx, f, f.repoPath("git/commits/"+commit), nil, "the tree of commit "+commit, &answer); err != nil {
		return "", err
	}

	if answer.Commit.Tree.SHA == "" {
		return "", forge.Refuse("cannot read the tree of commit %s: the answer holds no tree", commit)
	}

	return answer.Commit.Tree.SHA, nil
}

// TreeBlobs returns every file of a tree: its path, and its mode and the id of its content joined by a space. A folder is not listed.
// The pages of the answer are joined. A tree of more than maxPages pages is refused.
func (f *Forge) TreeBlobs(ctx context.Context, tree string) (map[string]string, error) {
	if !isID(tree) {
		return nil, forge.Refuse("%q is not a full tree id", tree)
	}

	files := map[string]string{}

	for page := 1; page <= maxPages; page++ {
		more, err := f.addTreePage(ctx, tree, page, files)
		if err != nil {
			return nil, err
		}

		if !more {
			return files, nil
		}
	}

	return nil, forge.Refusal("cannot read the tree "+tree, model.ErrMorePages)
}

// addTreePage adds the files of one page of the tree and reports whether more pages follow. A page with no entry that says more follow is an error.
func (f *Forge) addTreePage(ctx context.Context, tree string, page int, files map[string]string) (bool, error) {
	answer, err := f.treePage(ctx, tree, page)
	if err != nil {
		return false, err
	}

	answer.addTo(files)

	if answer.Truncated && len(answer.Tree) == 0 {
		return false, forge.Refuse("cannot read the tree %s: a page with no entry says that more follow", tree)
	}

	return answer.Truncated, nil
}

// treePage reads one page of the tree, with every entry below its folders.
func (f *Forge) treePage(ctx context.Context, tree string, page int) (treeAnswer, error) {
	query := url.Values{"recursive": {"true"}, "page": {strconv.Itoa(page)}, "per_page": {"1000"}}

	var answer treeAnswer

	err := getJSON(ctx, f, f.repoPath("git/trees/"+tree), query, "the tree "+tree, &answer)

	return answer, err
}

// addTo adds the path, mode and content id of each entry that is not a folder.
func (a treeAnswer) addTo(files map[string]string) {
	for _, entry := range a.Tree {
		if entry.Type != "tree" {
			files[entry.Path] = entry.Mode + " " + entry.SHA
		}
	}
}
