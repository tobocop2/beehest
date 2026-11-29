// Package gitlab implements forge.Forge over the glab command line: merge requests, reviews and checks.
package gitlab

import (
	"cmp"
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// Name is the name the GitLab forge is chosen by.
const Name model.ForgeName = "gitlab"

// Tool is the program that the GitLab forge needs on the path.
const Tool = "glab"

// CIFile is the file that holds the pipeline of a GitLab project. A change to it needs a token that can change CI.
const CIFile = ".gitlab-ci.yml"

// DefaultHost is the host of a project that names none.
const DefaultHost = "gitlab.com"

// Forge is the glab reads for one project, written group/project or group/subgroup/project.
type Forge struct {
	repo    string
	host    string
	project string
	run     proc.Runner
}

// New returns the forge of repo on host. The repo has two or more parts. An empty host is gitlab.com.
func New(repo, host string, run proc.Runner) (*Forge, error) {
	parts := strings.Split(repo, "/")
	if len(parts) < 2 || !allParts(parts) {
		return nil, forge.Refuse("The GitLab project must be written group/project, with any subgroups between.")
	}

	return &Forge{repo: repo, host: cmp.Or(host, DefaultHost), project: url.PathEscape(repo), run: run}, nil
}

func allParts(parts []string) bool {
	for _, part := range parts {
		if !model.IsRepoPart(part) {
			return false
		}
	}

	return true
}

// CloneURL is the HTTPS address of the repository.
func (f *Forge) CloneURL() string { return "https://" + f.host + "/" + f.repo + ".git" }

// ItemFields declares the fields that Item returns.
func (*Forge) ItemFields() []string { return []string{"branch", "head_sha", "pr", fieldAuthor} }

// Item returns the branch, head commit, number and author of a merge request.
func (f *Forge) Item(ctx context.Context, pr int) (map[string]string, error) {
	view, err := f.PRView(ctx, pr, "number", "headRefName", "headRefOid", fieldAuthor)
	if err != nil {
		return nil, err
	}

	return map[string]string{
		"branch":    model.Deref(view.HeadRefName),
		"head_sha":  model.Deref(view.HeadRefOid),
		"pr":        strconv.Itoa(view.Number),
		fieldAuthor: view.Author.Login,
	}, nil
}

// StackID is empty: GitLab has no stack of merge requests. The merge request is read first, so a number that GitLab does not know is an error and never an empty stack.
func (f *Forge) StackID(ctx context.Context, pr int) (string, error) {
	if _, err := f.getMergeRequest(ctx, pr); err != nil {
		return "", refuse(err, "cannot read pull request %d", pr)
	}

	return "", nil
}

// ExistingReview is not served on GitLab. No step of the engine reads it.
func (*Forge) ExistingReview(context.Context, int) ([]string, error) {
	return nil, forge.Refuse("The report of an existing review is not available on GitLab.")
}

// Overlap is not served on GitLab. No step of the engine reads it.
func (*Forge) Overlap(context.Context, model.OverlapRequest) (model.Overlap, error) {
	return model.Overlap{}, forge.Refuse("The overlap check is not available on GitLab.")
}
