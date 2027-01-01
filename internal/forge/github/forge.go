// Package github implements forge.Forge over the gh command line: pull requests, reviews and checks.
package github

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

const (
	argAPI         = "api"
	argPost        = "POST"
	argPatch       = "PATCH"
	argDelete      = "DELETE"
	argPR          = "pr"
	argList        = "list"
	argMerge       = "merge"
	argView        = "view"
	argRepo        = "--repo"
	argBody        = "--body"
	argEdit        = "edit"
	argJSON        = "--json"
	argLimit       = "--limit"
	argPaginate    = "--paginate"
	argSlurp       = "--slurp"
	argGraphQL     = "graphql"
	argJQ          = "--jq"
	cmdAPI         = "gh api"
	cmdGraphQL     = "gh api graphql"
	cmdPRList      = "gh pr list"
	cmdPRChecks    = "gh pr checks"
	cmdPRView      = "gh pr view"
	noChecksPrefix = "no checks reported on the "
	// noRequiredPrefix starts the line that gh prints for a pull request with no required check.
	noRequiredPrefix = "no required checks reported on the "
)

// Forge is the gh reads for one repository, written owner/name.
type Forge struct {
	repo  string
	owner string
	name  string
	run   proc.Runner
	// trusted is the accounts that the project lists.
	trusted model.TrustedAuthors
	// holders names whose reviews and threads hold the merge of a pull request of the owner.
	holders model.MergeHolders
}

// Name is the name the GitHub forge is chosen by.
const Name model.ForgeName = "github"

// Tool is the program that the GitHub forge needs on the path.
const Tool = "gh"

// WorkflowDir is the folder of the workflow files. A change there needs a token that can change CI.
const WorkflowDir = ".github/workflows/"

// WorkflowFix is the command that gives the token of gh the right to change workflow files.
const WorkflowFix = "gh auth refresh -h github.com -s workflow"

// WebCommitter is the account that GitHub commits with for a merge or an edit in the web page.
const WebCommitter = "web-flow"

// New returns the forge of repo, written owner/name. Any other spelling is refused.
func New(repo string, run proc.Runner) (*Forge, error) {
	owner, name, ok := model.SplitRepo(repo)
	if !ok {
		return nil, forge.Refuse("The repository must be written owner/name.")
	}

	return &Forge{repo: repo, owner: owner, name: name, run: run}, nil
}

// Trusting returns the forge with the accounts that the project lists. What those accounts wrote counts as the owner's.
func (f *Forge) Trusting(list model.TrustedAuthors) *Forge {
	return &Forge{repo: f.repo, owner: f.owner, name: f.name, run: f.run, trusted: list, holders: f.holders}
}

// HeldBy returns the forge with the holders that the project names. Its reads set aside what the other accounts wrote on a pull request of the owner.
func (f *Forge) HeldBy(holders model.MergeHolders) *Forge {
	return &Forge{repo: f.repo, owner: f.owner, name: f.name, run: f.run, trusted: f.trusted, holders: holders}
}

// MergeHolders returns the holders that the reads apply.
func (f *Forge) MergeHolders() model.MergeHolders { return f.holders }

// NewExec returns a forge that runs the gh binary on PATH.
func NewExec(repo string) (*Forge, error) {
	return New(repo, proc.NewExecRunner("gh", ""))
}

// readPages reads every page of a paginated REST list as one list.
func readPages[T any](ctx context.Context, f *Forge, path string) ([]T, error) {
	done := f.run.Run(ctx, []string{argAPI, argPaginate, argSlurp, "repos/" + f.repo + "/" + path})
	if done.ExitCode != 0 {
		return nil, refused(done, "the command failed")
	}

	return model.DecodePages[T](cmdAPI+" "+path, done.Stdout)
}

// Reviews returns every review of a pull request, all pages joined.
func (f *Forge) Reviews(ctx context.Context, pr int) ([]model.Review, error) {
	rows, err := readPages[restReview](ctx, f, "pulls/"+strconv.Itoa(pr)+"/reviews")
	if err != nil {
		return nil, forge.Refusal(fmt.Sprintf("could not read the reviews of pull request %d", pr), err)
	}

	reviews := make([]model.Review, len(rows))
	for i, row := range rows {
		reviews[i] = row.Review
		reviews[i].User = model.Account(row.User)
		reviews[i].Listed = f.trusted.Lists(reviews[i].User)
	}

	return f.sorted(ctx, pr, reviews)
}

// restUser is an account as the REST API prints it. Its id is the number that GraphQL names databaseId.
type restUser struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
}

// restReview and restComment are a review and a comment of the REST API with the number of the account.
type (
	restReview struct {
		model.Review

		User restUser `json:"user"`
	}
	restComment struct {
		model.Comment

		User restUser `json:"user"`
	}
)

// integrationAgrees refuses a round whose base and integration branch are both set and differ.
func integrationAgrees(base, integration string) error {
	if base == "" || integration == "" || base == integration {
		return nil
	}

	return forge.Refuse("The base branch is %s and the integration branch is %s. They must be the same branch.\n"+
		"        Both name the branch that pull requests target. Set both to that branch.\n"+
		"        Or leave the integration branch empty to turn the check off.", base, integration)
}

// PRBody returns the description text of a pull request as it is on GitHub. gh ends the text that --jq prints with one line break, which is no part of it.
func (f *Forge) PRBody(ctx context.Context, pr int) (string, error) {
	done := f.run.Run(ctx, []string{argPR, argView, strconv.Itoa(pr), "-R", f.repo, argJSON, "body", argJQ, ".body"})
	if done.ExitCode != 0 {
		return "", refused(done, "cannot read the body of pull request %d in %s, so the Closes lines at the first review are unknown.", pr, f.repo)
	}

	return strings.TrimSuffix(done.Stdout, "\n"), nil
}

// PRView returns the named fields of one pull request. A field not named is zero.
func (f *Forge) PRView(ctx context.Context, pr int, fields ...string) (model.PullRequest, error) {
	list := strings.Join(fields, ",")

	done := f.run.Run(ctx, []string{argPR, argView, strconv.Itoa(pr), argRepo, f.repo, argJSON, list})
	if done.ExitCode != 0 {
		return model.PullRequest{}, refused(done, "cannot read pull request %d (%s)", pr, list)
	}

	view, err := model.Decode[model.PullRequest](cmdPRView, done.Stdout)
	if err != nil {
		return view, forge.Refusal(fmt.Sprintf("cannot read pull request %d (%s)", pr, list), err)
	}

	return view, nil
}

// PullRead returns the state, head commit, base branch, author, assignees, draft flag, labels, linked issues and reviewers of one pull request.
// A read with no state, head, base, draft flag, label list or assignee list is refused.
func (f *Forge) PullRead(ctx context.Context, pr int) (model.PullFacts, error) {
	view, err := f.PRView(ctx, pr, "number", "state", "headRefOid", "baseRefName", "author", "assignees", "isDraft", "labels", "body", "reviews", "reviewRequests")
	if err != nil {
		return model.PullFacts{}, err
	}

	facts, err := view.Read(pr)
	if err != nil {
		return model.PullFacts{}, err
	}

	return facts, nil
}

// OpenPulls lists the open pull requests of the base branch, or every open pull request when base is empty, newest first. A pull request with no number, head branch or base branch is a hole.
// The list holds every pull request, holes included, and the error joins one *model.IncompletePull for each hole, so a caller can use the pull requests it can trust.
func (f *Forge) OpenPulls(ctx context.Context, base string) ([]model.OpenPull, error) {
	vars := f.ofRepository()
	if base != "" {
		vars = append(vars, "b="+base)
	}

	rows, err := readList[openNode](ctx, f, "cannot list the open pull requests", openPullsQuery, vars)
	if err != nil {
		return nil, err
	}

	pulls := make([]model.OpenPull, len(rows))

	var holes []error

	for i, row := range rows {
		pulls[i] = row.open(f.trusted)
		holes = append(holes, pulls[i].Check())
	}

	return pulls, errors.Join(holes...)
}

// CloneURL is the HTTPS address of the repository.
func (f *Forge) CloneURL() string { return "https://github.com/" + f.repo + ".git" }

// ItemFields declares the fields that Item returns.
func (*Forge) ItemFields() []string { return ItemFields() }

// ItemFields returns the fields that a GitHub forge declares for an item.
func ItemFields() []string { return []string{"branch", "head_sha", "pr", "author"} }

// Item returns the branch, head commit, number and author of a pull request. A field the forge does not send is empty.
func (f *Forge) Item(ctx context.Context, pr int) (map[string]string, error) {
	view, err := f.PRView(ctx, pr, "number", "headRefName", "headRefOid", "author")
	if err != nil {
		return nil, err
	}

	return map[string]string{
		"branch":   model.Deref(view.HeadRefName),
		"head_sha": model.Deref(view.HeadRefOid),
		"pr":       strconv.Itoa(view.Number),
		"author":   view.Author.Login,
	}, nil
}

// countsAnswer is the answer of the pull request read of the REST API. A nil count means the API sent null or no field.
type countsAnswer struct {
	Commits      *int `json:"commits"`
	ChangedFiles *int `json:"changed_files"`
}

// PullCounts returns the forge's own count of the commits and the changed files of a pull request. A count that is not sent is an error.
func (f *Forge) PullCounts(ctx context.Context, pr int) (commits, files int, err error) {
	base := fmt.Sprintf("cannot read the counts of pull request %d", pr)

	done := f.run.Run(ctx, []string{argAPI, "repos/" + f.repo + "/pulls/" + strconv.Itoa(pr)})
	if done.ExitCode != 0 {
		return 0, 0, refused(done, "%s", base)
	}

	answer, err := model.Decode[countsAnswer](cmdAPI, done.Stdout)
	if err != nil {
		return 0, 0, forge.Refusal(base, err)
	}

	if answer.Commits == nil || answer.ChangedFiles == nil {
		return 0, 0, forge.Refuse("%s: the answer has no count", base)
	}

	return *answer.Commits, *answer.ChangedFiles, nil
}

// commitRow is one commit of the REST list of a pull request. A null committer account is a committer with no linked login.
type commitRow struct {
	Committer *struct {
		Login string `json:"login"`
	} `json:"committer"`
	Commit struct {
		Committer struct {
			Email string `json:"email"`
		} `json:"committer"`
	} `json:"commit"`
}

// Committers returns the committer of each commit of a pull request, in the order of the commits.
// The commit list of gh pr view holds the authors only, so this reads the REST list.
func (f *Forge) Committers(ctx context.Context, pr int) ([]model.Committer, error) {
	rows, err := readPages[commitRow](ctx, f, "pulls/"+strconv.Itoa(pr)+"/commits")
	if err != nil {
		return nil, forge.Refusal(fmt.Sprintf("could not read the committers of pull request %d", pr), err)
	}

	committers := make([]model.Committer, len(rows))

	for i, row := range rows {
		committers[i].Email = row.Commit.Committer.Email

		if row.Committer != nil {
			committers[i].Login = row.Committer.Login
		}
	}

	return committers, nil
}

// timelineRow is one event of the timeline of a pull request. Actor is nil when the account is gone.
type timelineRow struct {
	Event string `json:"event"`
	Actor *struct {
		Login string `json:"login"`
	} `json:"actor"`
}

// ReadyMarks returns the login of each account that marked a pull request ready for review, in the order of the marks. A mark by an account that is gone has an empty login.
func (f *Forge) ReadyMarks(ctx context.Context, pr int) ([]string, error) {
	rows, err := readPages[timelineRow](ctx, f, "issues/"+strconv.Itoa(pr)+"/timeline")
	if err != nil {
		return nil, forge.Refusal(fmt.Sprintf("could not read the ready marks of pull request %d", pr), err)
	}

	marks := []string{}

	for _, row := range rows {
		if row.Event == "ready_for_review" {
			marks = append(marks, row.login())
		}
	}

	return marks, nil
}

func (r timelineRow) login() string {
	if r.Actor == nil {
		return ""
	}

	return r.Actor.Login
}

// PRList runs gh pr list with the limit and the arguments, which must name --json. An answer that fills the limit may be cut off and is refused.
func (f *Forge) PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error) {
	shown := strings.Join(args, " ")

	done := f.run.Run(ctx, append([]string{argPR, argList, argRepo, f.repo, argLimit, strconv.Itoa(limit)}, args...))
	if done.ExitCode != 0 {
		return nil, refused(done, "cannot list pull requests (%s)", shown)
	}

	rows, err := model.Decode[[]model.PullRequest](cmdPRList, done.Stdout)
	if err != nil {
		return nil, forge.Refusal(fmt.Sprintf("cannot parse the pull request list (%s)", shown), err)
	}

	if len(rows) >= limit {
		return nil, forge.Refuse("the pull request list returned %d of a limit of %d, so it may be cut off (%s). Raise the limit.", len(rows), limit, shown)
	}

	return rows, nil
}

// PRChecks returns the checks of a pull request as gh judges them, each with its event. A pull request with no checks gives an empty list.
// When a canceled check of another event would be set aside, a second read marks the checks that the forge requires.
func (f *Forge) PRChecks(ctx context.Context, pr int) ([]model.Check, error) {
	rows, err := f.readChecks(ctx, pr, noChecksPrefix)
	if err != nil {
		return nil, err
	}

	_, aside := model.SplitChecks(rows)
	if len(aside) == 0 {
		return rows, nil
	}

	if err := f.markRequired(ctx, pr, rows); err != nil {
		return nil, err
	}

	f.failTimedOut(ctx, rows)

	return rows, nil
}

// markRequired reads which checks the forge requires and marks their rows.
func (f *Forge) markRequired(ctx context.Context, pr int, rows []model.Check) error {
	required, err := f.readChecks(ctx, pr, noRequiredPrefix, "--required")
	if err != nil {
		return err
	}

	for i := range rows {
		rows[i].Required = slices.ContainsFunc(required, func(c model.Check) bool { return c.Name == rows[i].Name && c.Workflow == rows[i].Workflow })
	}

	return nil
}

// readChecks reads the checks of a pull request with the extra flags. none is the start of the line that gh prints when it has no check to list.
func (f *Forge) readChecks(ctx context.Context, pr int, none string, flags ...string) ([]model.Check, error) {
	base := fmt.Sprintf("cannot read the checks of pull request %d", pr)
	args := append([]string{argPR, "checks", strconv.Itoa(pr), argRepo, f.repo, argJSON, "name,bucket,workflow,link,state,event"}, flags...)

	done := f.run.Run(ctx, args)
	if done.ExitCode == 0 {
		rows, err := model.Decode[[]model.Check](cmdPRChecks, done.Stdout)
		if err != nil {
			return nil, forge.Refusal(base, err)
		}

		return rows, nil
	}

	if reportsNoChecks(done.Stderr, none) {
		return []model.Check{}, nil
	}

	return nil, refused(done, "%s", base)
}

// reportsNoChecks reports whether a line of the error text is the one gh prints for a pull request with no check to list, which starts with prefix.
func reportsNoChecks(stderr, prefix string) bool {
	for line := range strings.SplitSeq(stderr, "\n") {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}

	return false
}
