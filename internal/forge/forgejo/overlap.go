package forgejo

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// bigPullRequest is the count of files from which an open pull request is too big to compare.
	bigPullRequest = 100
	week           = 7 * 24 * time.Hour
	sinceLayout    = "2006-01-02T15:04:05Z"
	// shortSHA is the count of characters of a commit id that a finding shows.
	shortSHA = 9
)

// Overlap looks for open pull requests and new base commits that touch the files of a pull request or of a file list.
func (f *Forge) Overlap(ctx context.Context, req model.OverlapRequest) (model.Overlap, error) {
	names, since, err := f.overlapTarget(ctx, req)
	if err != nil {
		return model.Overlap{}, err
	}

	found := model.Overlap{}
	if err := f.openOverlap(ctx, names, req.PR, &found); err != nil {
		return found, err
	}

	if err := f.baseOverlap(ctx, req.Base, names, since, &found); err != nil {
		return found, err
	}

	found.Lines = append(found.Lines, fmt.Sprintf("overlap: %d finding(s) over %d file(s)", found.Found, len(names)))

	return found, nil
}

// overlapTarget returns the sorted file names to compare and the time to read the base commits from.
func (f *Forge) overlapTarget(ctx context.Context, req model.OverlapRequest) ([]string, string, error) {
	switch {
	case req.Base != "" && req.Integration != "" && req.Base != req.Integration:
		return nil, "", forge.Refuse("The base branch is %s and the integration branch is %s. They must be the same branch. Set both to the branch that pull requests target, or leave the integration branch empty.", req.Base, req.Integration)
	case req.PR == "" && req.Files == "":
		return nil, "", forge.Refuse("usage: beehest check overlap <pr> | --files <list> [--since <ISO date>]")
	case req.PR != "":
		return f.pullTarget(ctx, req)
	}

	return fileTarget(req)
}

// fileTarget reads the file list of the request.
func fileTarget(req model.OverlapRequest) ([]string, string, error) {
	text, err := os.ReadFile(req.Files)
	if err != nil {
		return nil, "", forge.Refuse("no file list at %s", req.Files)
	}

	names := slices.DeleteFunc(strings.Split(string(text), "\n"), func(line string) bool { return line == "" })
	slices.Sort(names)

	if len(names) == 0 {
		return nil, "", forge.Refuse("no files to compare. An empty list overlaps with nothing and proves nothing.")
	}

	since := req.Since
	if since == "" {
		since = req.Now.UTC().Add(-week).Format(sinceLayout)
	}

	return slices.Compact(names), since, nil
}

// pullTarget reads the files of the pull request and the time its first commit branched from the base.
func (f *Forge) pullTarget(ctx context.Context, req model.OverlapRequest) ([]string, string, error) {
	pr, err := strconv.Atoi(req.PR)
	if err != nil || pr < 1 {
		return nil, "", forge.Refuse("the pull request number must be digits, got %q", req.PR)
	}

	names, err := f.pullFiles(ctx, pr)
	if err != nil {
		return nil, "", err
	}

	if len(names) == 0 {
		return nil, "", forge.Refuse("no files to compare. #%s has no files, and an empty list proves nothing.", req.PR)
	}

	since, err := f.branchPoint(ctx, pr)

	return names, since, err
}

// parentRead is the answer of the read of a commit that gives its time.
type parentRead struct {
	Commit struct {
		Committer struct {
			Date string `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
}

// branchPoint returns the time of the parent of the first commit of a pull request, which is where it branched from its base.
func (f *Forge) branchPoint(ctx context.Context, pr int) (string, error) {
	base := "cannot find where pull request " + strconv.Itoa(pr) + " branched"

	commits, err := f.commits(ctx, pr)
	if err != nil {
		return "", err
	}

	if len(commits) == 0 || len(commits[0].Parents) == 0 {
		return "", forge.Refuse("%s: it has no commit with a parent", base)
	}

	var parent parentRead
	if err := getJSON(ctx, f, f.repoPath("git/commits/"+commits[0].Parents[0].SHA), nil, base, &parent); err != nil {
		return "", err
	}

	return parent.Commit.Committer.Date, nil
}

// openOverlap adds a finding for each other open pull request that shares a file, or that has too many files to compare.
func (f *Forge) openOverlap(ctx context.Context, names []string, skip string, found *model.Overlap) error {
	rows, err := f.pulls(ctx, stateOpen)
	if err != nil {
		return err
	}

	for _, row := range rows {
		if strconv.Itoa(row.Number) == skip {
			continue
		}

		files, err := f.pullFiles(ctx, row.Number)
		if err != nil {
			return err
		}

		addFinding(found, describeOpen(row, files, names))
	}

	return nil
}

// describeOpen returns the line for an open pull request that shares a file or is too big to compare, or an empty string.
func describeOpen(row pullAnswer, files, mine []string) string {
	shared := []string{}

	for _, file := range files {
		if slices.Contains(mine, file) {
			shared = append(shared, file)
		}
	}

	switch {
	case len(shared) > 0:
		return fmt.Sprintf("OPEN PR #%d by %s shares: %s (%s)", row.Number, model.OrNull(row.User.Login), strings.Join(shared, ", "), row.Title)
	case len(files) >= bigPullRequest:
		return fmt.Sprintf("UNCHECKED PR #%d by %s has 100 or more files; compare it by hand (%s)", row.Number, model.OrNull(row.User.Login), row.Title)
	}

	return ""
}

// addFinding adds the line as a finding. An empty line is no finding.
func addFinding(o *model.Overlap, line string) {
	if line != "" {
		o.Lines = append(o.Lines, line)
		o.Found++
	}
}

// historyRow is one commit of the history of a file.
type historyRow struct {
	SHA    string `json:"sha"`
	Commit struct {
		Message string `json:"message"`
	} `json:"commit"`
}

// baseOverlap adds a finding for each file that a commit of the base touched since the time.
func (f *Forge) baseOverlap(ctx context.Context, base string, names []string, since string, found *model.Overlap) error {
	for _, name := range names {
		query := url.Values{"sha": {base}, "path": {name}, "since": {since}}

		hits, err := getPages[historyRow](ctx, f, f.repoPath("commits"), query, "the history of "+name+" on "+base)
		if err != nil {
			return err
		}

		for _, hit := range hits {
			subject, _, _ := strings.Cut(hit.Commit.Message, "\n")
			found.Lines = append(found.Lines, fmt.Sprintf("ON %s since %s, %s: %s %s", base, since, name, model.FirstRunes(hit.SHA, shortSHA), subject))
		}

		if len(hits) > 0 {
			found.Found++
		}
	}

	return nil
}
