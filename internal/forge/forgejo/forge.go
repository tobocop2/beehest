package forgejo

import (
	"context"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// The names that gh gives to fields of a pull request, and that the calls of the instance share.
const (
	fieldAuthor = "author"
	fieldState  = "state"
	fieldTitle  = "title"
	fieldBody   = "body"
)

// ItemFields declares the fields that Item returns.
func (*Forge) ItemFields() []string { return []string{"branch", "head_sha", "pr", fieldAuthor} }

// Item returns the branch, head commit, number and author of a pull request. A field the instance does not send is empty.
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

// userRead is the answer of the read of the user that the token belongs to.
type userRead struct {
	Login string `json:"login"`
}

// Login returns the login of the account that the token of the forge belongs to.
func (f *Forge) Login(ctx context.Context) (string, error) {
	var user userRead
	if err := getJSON(ctx, f, "user", nil, "the account of the token", &user); err != nil {
		return "", err
	}

	if user.Login == "" {
		return "", forge.Refuse("cannot read the account of the token: the answer holds no login")
	}

	return user.Login, nil
}

// repoRead is the answer of the repository read.
type repoRead struct {
	DefaultBranch string `json:"default_branch"`
	HasActions    *bool  `json:"has_actions"`
	// OriginalURL is the address that the repository was imported from, or empty.
	OriginalURL string `json:"original_url"`
}

// readRepo reads the repository.
func (f *Forge) readRepo(ctx context.Context) (repoRead, error) {
	var repo repoRead
	err := getJSON(ctx, f, strings.TrimSuffix(f.repoPath(""), "/"), nil, "the repository "+f.repo, &repo)

	return repo, err
}

// DefaultBranch returns the name of the default branch of the repository.
func (f *Forge) DefaultBranch(ctx context.Context) (string, error) {
	repo, err := f.readRepo(ctx)
	if err != nil {
		return "", err
	}

	if repo.DefaultBranch == "" {
		return "", forge.Refuse("cannot read the default branch of %s: the answer holds none", f.repo)
	}

	return repo.DefaultBranch, nil
}

// BranchRef returns the commit that a branch points at. A branch that does not exist is found false with no error.
func (f *Forge) BranchRef(ctx context.Context, branch string) (string, bool, error) {
	var found branchAnswer

	err := getJSON(ctx, f, f.repoPath("branches/"+escapePath(branch)), nil, "the branch "+branch, &found)

	switch {
	case isMissing(err):
		return "", false, nil
	case err != nil:
		return "", false, err
	case found.Commit.ID == "":
		return "", false, forge.Refuse("cannot read the branch %s: the answer holds no commit", branch)
	}

	return found.Commit.ID, true, nil
}

// isMissing reports whether the read failed because the instance answered 404.
func isMissing(err error) bool { return answered(err, statusNotFound) }

// statusNotFound is the status of an answer about a thing that does not exist.
const statusNotFound = 404

// issueRead is the answer of the issue read.
type issueRead struct {
	Title string `json:"title"`
	State string `json:"state"`
}

// readIssue reads issue number.
func (f *Forge) readIssue(ctx context.Context, number int, what string) (issueRead, error) {
	var issue issueRead

	err := getJSON(ctx, f, f.repoPath("issues/"+strconv.Itoa(number)), nil, what, &issue)

	return issue, err
}

// Title returns the title of an issue or pull request.
func (f *Forge) Title(ctx context.Context, number int) (string, error) {
	issue, err := f.readIssue(ctx, number, "the title of #"+strconv.Itoa(number))

	return issue.Title, err
}

// IssueState returns the state of an issue as the forge names it: OPEN or CLOSED.
func (f *Forge) IssueState(ctx context.Context, number int) (string, error) {
	issue, err := f.readIssue(ctx, number, "the state of issue #"+strconv.Itoa(number))
	if err != nil {
		return "", err
	}

	state := strings.ToUpper(issue.State)
	if state != "OPEN" && state != "CLOSED" {
		return "", forge.Refuse("cannot read the state of issue #%d: the instance answered %q", number, issue.State)
	}

	return state, nil
}
