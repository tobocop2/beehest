package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	cmdIssueView = "gh issue view"
	notStarted   = "was not started"
	timeLimit    = "exceeded the maximum execution time"
	ownBase      = "cannot read our open pull requests"

	ownQuery = "query($q:String!,$endCursor:String){" + searchedList + "{... on PullRequest{" +
		"number isDraft baseRefName title commits(last:1){nodes{commit{committedDate}}} " +
		"reviews(first:100){totalCount nodes{author{login} submittedAt}} " +
		"latestOpinionatedReviews(first:100,writersOnly:false){totalCount nodes{author{login} state commit{oid}}} " +
		"reviewThreads(first:100){totalCount nodes{isResolved}}}}}}"
)

type ownNode struct {
	Number      int    `json:"number"`
	IsDraft     bool   `json:"isDraft"`
	BaseRefName string `json:"baseRefName"`
	Title       string `json:"title"`
	Commits     struct {
		Nodes []struct {
			Commit struct {
				CommittedDate string `json:"committedDate"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
	Reviews struct {
		TotalCount int `json:"totalCount"`
		Nodes      []struct {
			Author      model.Account `json:"author"`
			SubmittedAt *string       `json:"submittedAt"`
		} `json:"nodes"`
	} `json:"reviews"`
	Latest  *reviewPage `json:"latestOpinionatedReviews"`
	Threads *threadPage `json:"reviewThreads"`
}

// OwnPulls reads the reviews, change requests, threads and last push of every open pull request of an author in one call.
// The pull requests come in pages of 100 up to 1000, sorted by number; more than 1000 is a refusal. A pull request with more reviews, change requests or threads than one page is read again
// one list at a time; a list the per-pull-request read also refuses for length is marked unknown.
// When the project names the merge holders, a pull request with a change request or an open thread is read again too: the batched answer does not say who wrote in a thread.
func (f *Forge) OwnPulls(ctx context.Context, author string) ([]model.OwnPull, error) {
	nodes, err := f.searchOwn(ctx, author)
	if err != nil {
		return nil, err
	}

	pulls := make([]model.OwnPull, 0, len(nodes))

	for _, node := range nodes {
		pull, err := f.ownPull(ctx, node)
		if err != nil {
			return nil, err
		}

		pulls = append(pulls, pull)
	}

	slices.SortFunc(pulls, func(a, b model.OwnPull) int { return cmp.Compare(a.Number, b.Number) })

	return pulls, nil
}

// searchOwn runs the batched search as one paged list read and returns every pull request node.
// A node count that differs from the count the forge reports is a refusal. The search gives at most 1000 rows, so a count above 1000 is a cut list.
func (f *Forge) searchOwn(ctx context.Context, author string) ([]ownNode, error) {
	return readList[ownNode](ctx, f, ownBase, ownQuery, []string{"q=repo:" + f.repo + " is:pr is:open author:" + author})
}

// ownPull builds the state of one pull request. A list longer than one page is read again with the per-pull-request reads.
func (f *Forge) ownPull(ctx context.Context, node ownNode) (model.OwnPull, error) {
	pull := model.OwnPull{Number: node.Number, Draft: node.IsDraft, Base: node.BaseRefName, Title: node.Title, Reviews: []model.ReviewStamp{}, ChangeRequests: []model.ChangeRequest{}}

	if len(node.Commits.Nodes) > 0 {
		pull.Push = node.Commits.Nodes[0].Commit.CommittedDate
	}

	if err := f.fillReviews(ctx, &pull, node); err != nil {
		return model.OwnPull{}, err
	}

	if err := f.fillChanges(ctx, &pull, node.Latest); err != nil {
		return model.OwnPull{}, err
	}

	return pull, f.fillThreads(ctx, &pull, node.Threads)
}

func (f *Forge) fillReviews(ctx context.Context, pull *model.OwnPull, node ownNode) error {
	if node.Reviews.TotalCount > len(node.Reviews.Nodes) {
		all, err := f.Reviews(ctx, pull.Number)
		if err != nil {
			return err
		}

		for _, review := range all {
			pull.Reviews = appendStamp(pull.Reviews, review.User.Login, review.SubmittedAt)
		}

		return nil
	}

	for _, review := range node.Reviews.Nodes {
		pull.Reviews = appendStamp(pull.Reviews, review.Author.Login, review.SubmittedAt)
	}

	return nil
}

func appendStamp(stamps []model.ReviewStamp, login string, at *string) []model.ReviewStamp {
	if at == nil {
		return stamps
	}

	return append(stamps, model.ReviewStamp{Login: login, SubmittedAt: *at})
}

func (f *Forge) fillChanges(ctx context.Context, pull *model.OwnPull, latest *reviewPage) error {
	switch {
	case latest == nil:
		return nil
	case latest.TotalCount <= len(latest.Nodes):
		pull.ChangesKnown, pull.ChangeRequests = true, standing(latest.Nodes)
		if f.holders != model.HoldersRelated || len(pull.ChangeRequests) == 0 {
			return nil
		}
	}

	found, err := f.OpenChangeRequests(ctx, pull.Number)
	if errors.Is(err, model.ErrMorePages) {
		return nil
	}

	pull.ChangesKnown, pull.ChangeRequests = err == nil, found

	return err
}

func (f *Forge) fillThreads(ctx context.Context, pull *model.OwnPull, threads *threadPage) error {
	switch {
	case threads == nil:
		return nil
	case threads.TotalCount <= len(threads.Nodes):
		pull.ThreadsKnown, pull.OpenThreads = true, len(unresolved(threads.Nodes))
		if f.holders != model.HoldersRelated || pull.OpenThreads == 0 {
			return nil
		}
	}

	open, err := f.UnresolvedThreads(ctx, pull.Number)
	if errors.Is(err, model.ErrMorePages) {
		return nil
	}

	pull.ThreadsKnown, pull.OpenThreads = err == nil, len(open)

	return err
}

// Title returns the title of an issue or pull request.
func (f *Forge) Title(ctx context.Context, number int) (string, error) {
	text, err := f.issueField(ctx, number, "title", fmt.Sprintf("cannot read the title of #%d", number))

	return strings.TrimSuffix(text, "\n"), err
}

// issueField prints one field of an issue with gh issue view. A failed read is a refusal with the message.
func (f *Forge) issueField(ctx context.Context, number int, field, message string) (string, error) {
	done := f.run.Run(ctx, []string{"issue", argView, strconv.Itoa(number), "-R", f.repo, argJSON, field, argJQ, "." + field})
	if done.ExitCode != 0 {
		return "", refused(done, "%s", message)
	}

	return done.Stdout, nil
}

// IssueState returns the state of an issue as the forge names it: OPEN or CLOSED.
func (f *Forge) IssueState(ctx context.Context, number int) (string, error) {
	base := fmt.Sprintf("cannot read the state of issue #%d", number)

	text, err := f.issueField(ctx, number, "state", base)
	if err != nil {
		return "", err
	}

	state := strings.ToUpper(strings.TrimSpace(text))
	if state != "OPEN" && state != "CLOSED" {
		return "", forge.Refuse("%s: the forge answered %q", base, state)
	}

	return state, nil
}

// IssueAssignees returns the logins that hold an issue. An empty repo reads the repository of the forge, and any other repo is read on that repository.
func (f *Forge) IssueAssignees(ctx context.Context, repo string, number int) ([]string, error) {
	if repo == "" {
		repo = f.repo
	}

	base := fmt.Sprintf("cannot read the assignees of %s#%d", repo, number)

	done := f.run.Run(ctx, []string{"issue", argView, strconv.Itoa(number), "-R", repo, argJSON, "assignees", argJQ, ".assignees[].login"})
	if done.ExitCode != 0 {
		return nil, refused(done, "%s", base)
	}

	return strings.Fields(done.Stdout), nil
}

type annotation struct {
	Message *string `json:"message"`
}

// CheckNotStarted reports whether the first annotation of a check run, named by the last part of its link, says the run was not started.
func (f *Forge) CheckNotStarted(ctx context.Context, link string) (bool, error) {
	notes, err := f.annotations(ctx, link)
	if err != nil {
		return false, err
	}

	return len(notes) > 0 && says(notes[0], notStarted), nil
}

// annotations reads every annotation of a check run, named by the last part of its link.
func (f *Forge) annotations(ctx context.Context, link string) ([]annotation, error) {
	id := link[strings.LastIndex(link, "/")+1:]
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return nil, forge.Refuse("the link %q does not end in a check run number", link)
	}

	notes, err := readPages[annotation](ctx, f, "check-runs/"+id+"/annotations?per_page=100")
	if err != nil {
		return nil, forge.Refusal("cannot read the annotations of check run "+id, err)
	}

	return notes, nil
}

func says(note annotation, text string) bool {
	return note.Message != nil && strings.Contains(*note.Message, text)
}

// failTimedOut marks as failed each run that a merge would leave out and that reached its time limit, which GitHub reports as canceled.
// A run whose annotations cannot be read is marked too, so that it counts.
func (f *Forge) failTimedOut(ctx context.Context, rows []model.Check) {
	_, aside := model.SplitChecks(rows)

	for i := range rows {
		if !slices.Contains(aside, rows[i]) {
			continue
		}

		if cause := f.cancelCause(ctx, rows[i].Link); cause != "" {
			rows[i].Bucket, rows[i].Cause = model.CheckFail, cause
		}
	}
}

// cancelCause is why the canceled run behind link counts as failed, or empty when its annotations name no time limit.
func (f *Forge) cancelCause(ctx context.Context, link string) model.CancelCause {
	notes, err := f.annotations(ctx, link)

	switch {
	case err != nil:
		return model.CancelUnread
	case slices.ContainsFunc(notes, func(n annotation) bool { return says(n, timeLimit) }):
		return model.CancelTimeLimit
	}

	return ""
}
