package gitlab

import (
	"context"
	"errors"
	"net/url"
	"strconv"

	"github.com/tobocop2/beehest/internal/model"
)

// The roles of GitLab that the association words stand for.
const (
	levelOwner       = 50
	levelDeveloper   = 30
	levelContributor = 10
)

// associationOf is how a role stands to the project, in the words that the engine reads. Only an owner is the owner.
func associationOf(level int) model.Association {
	switch {
	case level >= levelOwner:
		return model.AssociationOwner
	case level >= levelDeveloper:
		return model.AssociationCollaborator
	case level >= levelContributor:
		return model.AssociationContributor
	}

	return model.AssociationNone
}

// standing is how an account stands to the project. An account that is no member is none.
func (f *Forge) standing(ctx context.Context, account int) (model.Association, error) {
	member, err := read[accessLevel](ctx, f, f.projectPath("/members/all/"+strconv.Itoa(account)))
	if isStatus(err, httpGone) {
		return model.AssociationNone, nil
	}

	if err != nil {
		return "", refuse(err, "cannot read how account %d stands to %s", account, f.repo)
	}

	return associationOf(member.AccessLevel), nil
}

// Association returns how the author of a merge request stands to the project.
func (f *Forge) Association(ctx context.Context, number int) (model.Association, error) {
	mr, err := f.getMergeRequest(ctx, number)
	if err != nil {
		return "", refuse(err, "cannot read the author of #%d", number)
	}

	return f.standing(ctx, mr.Author.ID)
}

// associations remembers how each author of one list stands, so a list reads each member once.
type associations struct {
	forge *Forge
	known map[int]model.Association
}

func (a associations) of(ctx context.Context, account int) (model.Association, error) {
	if word, found := a.known[account]; found {
		return word, nil
	}

	word, err := a.forge.standing(ctx, account)
	if err != nil {
		return "", err
	}

	a.known[account] = word

	return word, nil
}

// listPulls lists merge requests with the query, each with the association of its author.
func (f *Forge) listPulls(ctx context.Context, query url.Values, base string) ([]model.PullRequest, error) {
	rows, err := readAll[mergeRequest](ctx, f, f.projectPath("/merge_requests?"+query.Encode()))
	if err != nil {
		return nil, refuse(err, "%s", base)
	}

	return f.withAssociations(ctx, rows)
}

func (f *Forge) withAssociations(ctx context.Context, rows []mergeRequest) ([]model.PullRequest, error) {
	known := associations{forge: f, known: map[int]model.Association{}}
	pulls := make([]model.PullRequest, len(rows))

	for i, row := range rows {
		view := row.view()

		word, err := known.of(ctx, row.Author.ID)
		if err != nil {
			return nil, err
		}

		view.Association = string(word)

		if pulls[i], err = view.pullRequest(); err != nil {
			return nil, err
		}
	}

	return pulls, nil
}

// BranchPulls lists the merge requests in every state whose source is the branch, with the association of each author.
func (f *Forge) BranchPulls(ctx context.Context, branch string) ([]model.PullRequest, error) {
	query := url.Values{queryState: {stateAll}, "source_branch": {branch}}

	return f.listPulls(ctx, query, "cannot list the pull requests of branch "+branch)
}

// SearchPulls lists the merge requests in every state whose title or description holds the words, with the association of each author.
func (f *Forge) SearchPulls(ctx context.Context, words string) ([]model.PullRequest, error) {
	query := url.Values{queryState: {stateAll}, "search": {words}, "in": {"title,description"}}

	return f.listPulls(ctx, query, "cannot search the pull requests ("+words+")")
}

// decisionOf is the review word of a merge request: approved, changes requested, or none.
func (f *Forge) decisionOf(ctx context.Context, mr mergeRequest) (string, error) {
	answer, err := read[approvals](ctx, f, f.mergeRequestPath(mr.IID, "/approvals"))
	if err != nil {
		return "", refuse(err, "could not read the reviews of pull request %d", mr.IID)
	}

	switch {
	case mr.MergeStatus == requestedChanges:
		return "CHANGES_REQUESTED", nil
	case len(answer.ApprovedBy) > 0:
		return "APPROVED", nil
	}

	return "", nil
}

// OpenPulls lists the open merge requests of the target branch, or every open merge request when base is empty. A merge request with no number, source or target is a hole:
// the list still holds it, and the error joins one *model.IncompletePull for each hole.
func (f *Forge) OpenPulls(ctx context.Context, base string) ([]model.OpenPull, error) {
	query := url.Values{queryState: {stateOpened}, queryScope: {stateAll}}
	if base != "" {
		query.Set("target_branch", base)
	}

	rows, err := readAll[mergeRequest](ctx, f, f.projectPath("/merge_requests?"+query.Encode()))
	if err != nil {
		return nil, refuse(err, "cannot list the open pull requests")
	}

	return f.openPullsOf(ctx, rows)
}

func (f *Forge) openPullsOf(ctx context.Context, rows []mergeRequest) ([]model.OpenPull, error) {
	known := associations{forge: f, known: map[int]model.Association{}}
	pulls := make([]model.OpenPull, len(rows))

	var holes []error

	for i, row := range rows {
		var err error

		if pulls[i], err = f.openPull(ctx, row, known); err != nil {
			return nil, err
		}

		holes = append(holes, pulls[i].Check())
	}

	return pulls, errors.Join(holes...)
}

func (f *Forge) openPull(ctx context.Context, row mergeRequest, known associations) (model.OpenPull, error) {
	pull, err := row.view().pullRequest()
	if err != nil {
		return model.OpenPull{}, err
	}

	open := pull.Open()

	word, err := known.of(ctx, row.Author.ID)
	if err != nil {
		return model.OpenPull{}, err
	}

	open.Association = word

	open.ReviewDecision, err = f.decisionOf(ctx, row)

	return open, err
}

// IssueAssignees returns the logins that hold an issue. An empty repo is the project of the forge. A failed read is an error.
func (f *Forge) IssueAssignees(ctx context.Context, repo string, number int) ([]string, error) {
	path := f.projectPath("/issues/" + strconv.Itoa(number))
	if repo != "" {
		path = "projects/" + url.PathEscape(repo) + "/issues/" + strconv.Itoa(number)
	}

	answer, err := read[issue](ctx, f, path)
	if err != nil {
		return nil, refuse(err, "cannot read the assignees of issue %d", number)
	}

	names := []string{}
	for _, one := range answer.Assignees {
		names = append(names, one.Username)
	}

	return names, nil
}

// OwnPulls returns the review state of the open merge requests of an author: the time of the last push, the approvals, the change request that stands and the open threads.
func (f *Forge) OwnPulls(ctx context.Context, author string) ([]model.OwnPull, error) {
	query := url.Values{queryState: {stateOpened}, queryScope: {stateAll}, "author_username": {author}}

	rows, err := readAll[mergeRequest](ctx, f, f.projectPath("/merge_requests?"+query.Encode()))
	if err != nil {
		return nil, refuse(err, "cannot list the pull requests of %s", author)
	}

	own := make([]model.OwnPull, len(rows))

	for i, row := range rows {
		own[i], err = f.ownPull(ctx, row)
		if err != nil {
			return nil, err
		}
	}

	return own, nil
}

func (f *Forge) ownPull(ctx context.Context, row mergeRequest) (model.OwnPull, error) {
	pull := model.OwnPull{
		Number: row.IID, Draft: row.Draft != nil && *row.Draft, Base: row.TargetBranch, Title: row.Title, Reviews: []model.ReviewStamp{},
		ChangeRequests: []model.ChangeRequest{}, ChangesKnown: true, ThreadsKnown: true,
	}

	commits, err := f.commitRows(ctx, row.IID)
	if err != nil {
		return model.OwnPull{}, err
	}

	if len(commits) > 0 {
		pull.Push = commits[0].CommittedDate
	}

	pull.ChangeRequests = changeRequestsOf(row)

	err = f.fillStanding(ctx, &pull)

	return pull, err
}

// fillStanding adds the approvals and the open threads of the merge request.
func (f *Forge) fillStanding(ctx context.Context, pull *model.OwnPull) error {
	reviews, err := f.Reviews(ctx, pull.Number)
	if err != nil {
		return err
	}

	for _, one := range reviews {
		pull.Reviews = append(pull.Reviews, model.ReviewStamp{Login: one.User.Login, SubmittedAt: model.Deref(one.SubmittedAt)})
	}

	threads, err := f.UnresolvedThreads(ctx, pull.Number)
	pull.OpenThreads = len(threads)

	return err
}
