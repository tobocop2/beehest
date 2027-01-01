package github

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/closing"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	flagRaw   = "-f"
	flagTyped = "-F"

	// pushField says whether the author of a review can push to the repository. Only a review has it.
	pushField = "authorCanPushToRepository"

	changesStart = "query($o:String!,$n:String!,$p:Int!){repository(owner:$o,name:$n){pullRequest(" +
		"number:$p){latestOpinionatedReviews(first:100,writersOnly:false){totalCount nodes{" +
		"author{type:__typename " + model.AccountFields + "} authorAssociation state commit{oid}"
	changesEnd   = "}} " + authorNode + "}}}"
	threadsStart = "query($o:String!,$n:String!,$p:Int!){repository(owner:$o,name:$n){pullRequest(" +
		"number:$p){reviewThreads(first:100){totalCount nodes{id isResolved path line " +
		"comments(first:100){totalCount nodes{id author{type:__typename " + model.AccountFields + "} authorAssociation body url createdAt"
	threadsEnd = "}}}} " + authorNode + "}}}"
	// reviewPush is the push access of the author of the review that holds a comment, with that author.
	reviewPush = " pullRequestReview{" + pushField + " author{" + model.AccountFields + "}}"

	stackQuery = "query($o:String!,$n:String!,$p:Int!){repository(owner:$o,name:$n){pullRequest(" +
		"number:$p){stack{id}}}}"
	stackNumberQuery = "query($o:String!,$n:String!,$p:Int!){repository(owner:$o,name:$n){pullRequest(" +
		"number:$p){stack{number}}}}"
	closingQuery = "query($o:String!,$n:String!,$p:Int!){repository(owner:$o,name:$n){defaultBranchRef{name} pullRequest(" +
		"number:$p){baseRefName baseRepository{nameWithOwner} body commits(first:100){totalCount nodes{commit{message}}} " +
		"closingIssuesReferences(first:100){totalCount nodes{number repository{nameWithOwner}}}}}}"
	associationQuery = "query($o:String!,$n:String!,$p:Int!){repository(owner:$o,name:$n){issueOrPullRequest(" +
		"number:$p){... on Issue{" + authorNode + "} ... on PullRequest{" + authorNode + "}}}}"
	authorNode = "author{" + model.AccountFields + "} authorAssociation"
)

type envelope[T any] struct {
	Data *struct {
		Repository *struct {
			PullRequest *T `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
}

// pull returns the pull request of the answer, or nil when the answer holds none.
func (e envelope[T]) pull() *T {
	if e.Data == nil || e.Data.Repository == nil {
		return nil
	}

	return e.Data.Repository.PullRequest
}

type reviewNode struct {
	Author            writerNode        `json:"author"`
	AuthorAssociation model.Association `json:"authorAssociation"`
	State             model.ReviewState `json:"state"`
	Commit            struct{ Oid string }
	// CanPush is nil when the query did not ask for it or the answer does not say it.
	CanPush *bool `json:"authorCanPushToRepository"`
}

// writerNode is the author of a review or of a comment. Type is the GraphQL type name of the account. An account that is gone is null in the answer, and has no login.
type writerNode struct {
	model.Account

	Type string `json:"type"`
}

// pullAuthor is the author of the pull request that a query reads beside its reviews or its threads.
type pullAuthor struct {
	Author            model.Account     `json:"author"`
	AuthorAssociation model.Association `json:"authorAssociation"`
}

// authored is the author of the pull request as the rule of the merge holders reads it.
func (p pullAuthor) authored(pr int, trusted model.TrustedAuthors) model.Authored {
	return model.Authored{Number: pr, Association: p.AuthorAssociation, Account: p.Author, Listed: trusted.Lists(p.Author)}
}

// reviewPull is the answer of the query for the last review of each account.
type reviewPull struct {
	pullAuthor

	Latest *reviewPage `json:"latestOpinionatedReviews"`
}

// threadPull is the answer of the query for the review threads.
type threadPull struct {
	pullAuthor

	Threads *threadRows `json:"reviewThreads"`
}

type reviewPage struct {
	TotalCount int          `json:"totalCount"`
	Nodes      []reviewNode `json:"nodes"`
}

type threadNode struct {
	IsResolved bool    `json:"isResolved"`
	Path       *string `json:"path"`
	Line       *int    `json:"line"`
	Comments   struct {
		Nodes []model.ThreadComment `json:"nodes"`
	} `json:"comments"`
}

type threadPage struct {
	TotalCount int          `json:"totalCount"`
	Nodes      []threadNode `json:"nodes"`
}

// graphql runs one query for a pull request. The owner and the name go as strings; the number goes typed.
func (f *Forge) graphql(ctx context.Context, pr int, query string) model.CommandResult {
	return f.run.Run(ctx, []string{argAPI, argGraphQL, flagRaw, "o=" + f.owner, flagRaw, "n=" + f.name, flagTyped, "p=" + strconv.Itoa(pr), flagRaw, "query=" + query})
}

// readPull runs a query and decodes the pull request part of the answer. A nil result means the answer holds none.
func readPull[T any](ctx context.Context, f *Forge, pr int, query, base string) (*T, error) {
	return decodePull[T](f.graphql(ctx, pr, query), base)
}

// readHeld runs the plain query, or with the setting related the one with push, which also asks who can push.
// A server that does not know that field gets the plain query. Its answer does not say who can push, so each account holds.
func readHeld[T any](ctx context.Context, f *Forge, pr int, plain, push, base string) (*T, error) {
	if f.holders != model.HoldersRelated {
		return readPull[T](ctx, f, pr, plain, base)
	}

	done := f.graphql(ctx, pr, push)
	if done.ExitCode != 0 && strings.Contains(done.Stderr, pushField) {
		return readPull[T](ctx, f, pr, plain, base)
	}

	return decodePull[T](done, base)
}

// decodePull decodes the pull request part of the answer of a query.
func decodePull[T any](done model.CommandResult, base string) (*T, error) {
	if done.ExitCode != 0 {
		return nil, refused(done, "%s", base)
	}

	answer, err := model.Decode[envelope[T]](cmdGraphQL, done.Stdout)
	if err != nil {
		return nil, forge.Refusal(base, err)
	}

	return answer.pull(), nil
}

// OpenChangeRequests returns the change requests that still stand. More reviewers than one page, or a failed read, is a refusal.
func (f *Forge) OpenChangeRequests(ctx context.Context, pr int) ([]model.ChangeRequest, error) {
	base := reviewsBase(pr)

	pull, err := f.latestReviews(ctx, pr)
	if err != nil {
		return nil, err
	}

	more := fmt.Sprintf("pull request %d has reviews from more than one page of reviewers; the rest are unknown", pr)
	if err := fullPage(pull.Latest.Nodes, pull.Latest.TotalCount, base, "review list", more); err != nil {
		return nil, err
	}

	return standing(f.holding(pull.authored(pr, f.trusted), pull.Latest.Nodes)), nil
}

// reviewsBase starts the refusal of a failed read of the reviews.
func reviewsBase(pr int) string {
	return fmt.Sprintf("could not read the reviews of pull request %d", pr)
}

// latestReviews reads the last review of each account that approves or asks for changes, and the author of the pull request.
func (f *Forge) latestReviews(ctx context.Context, pr int) (*reviewPull, error) {
	base := reviewsBase(pr)

	pull, err := readHeld[reviewPull](ctx, f, pr, changesStart+changesEnd, changesStart+" "+pushField+changesEnd, base)
	if err != nil {
		return nil, err
	}

	if pull == nil || pull.Latest == nil {
		return nil, forge.Refuse("%s: the answer holds none", base)
	}

	return pull, nil
}

// holding is the reviews that the setting of the merge holders does not set aside.
func (f *Forge) holding(author model.Authored, nodes []reviewNode) []reviewNode {
	return slices.DeleteFunc(nodes, func(node reviewNode) bool {
		return f.holders.SetsAside(author, node.by(f.trusted))
	})
}

// fullPage refuses an answer with no node list, and an answer whose total is more than the nodes it holds.
func fullPage[N any](nodes []N, total int, base, list, more string) error {
	if nodes == nil {
		return forge.Refuse("%s: the answer holds no %s", base, list)
	}

	if total > len(nodes) {
		return &forge.Error{Code: forge.CodeRefused, Message: more, Err: model.ErrMorePages}
	}

	return nil
}

func standing(nodes []reviewNode) []model.ChangeRequest {
	found := []model.ChangeRequest{}

	for _, node := range nodes {
		if node.State == model.ReviewChangesRequested {
			found = append(found, model.ChangeRequest{Login: node.Author.Login, Commit: node.Commit.Oid})
		}
	}

	return found
}

// by is who wrote the review.
func (n reviewNode) by(trusted model.TrustedAuthors) model.ThreadNote {
	return noteOf(n.Author, n.AuthorAssociation, n.CanPush, trusted)
}

// noteOf is who wrote a review or a comment, with no text. Bot is true for a bot type or a login that ends in [bot]. A nil canPush is a push access that is not known.
func noteOf(author writerNode, association model.Association, canPush *bool, trusted model.TrustedAuthors) model.ThreadNote {
	return model.ThreadNote{
		Author: author.Login, Bot: author.Type == typeBot || model.IsBotLogin(author.Login), Association: association, Listed: trusted.Lists(author.Account),
		NoPush: canPush != nil && !*canPush,
	}
}

// noteNode is one comment of a thread, as the thread query lists it.
type noteNode struct {
	Author            writerNode        `json:"author"`
	AuthorAssociation model.Association `json:"authorAssociation"`
	Body              string            `json:"body"`
	URL               string            `json:"url"`
	CreatedAt         string            `json:"createdAt"`
	// Review is the review that holds the comment, or nil when the query did not ask for it or the comment has none.
	Review *struct {
		Author  model.Account `json:"author"`
		CanPush *bool         `json:"authorCanPushToRepository"`
	} `json:"pullRequestReview"`
}

// canPush is the push access of the author of the comment, which the forge gives only for the author of its review. It is nil when the two are not the same account.
func (n noteNode) canPush() *bool {
	if n.Review == nil || n.Review.Author != n.Author.Account {
		return nil
	}

	return n.Review.CanPush
}

// threadRow is one review thread with its comments, as the thread query lists it.
type threadRow struct {
	ID         string  `json:"id"`
	IsResolved bool    `json:"isResolved"`
	Path       *string `json:"path"`
	Line       *int    `json:"line"`
	Comments   struct {
		TotalCount int        `json:"totalCount"`
		Nodes      []noteNode `json:"nodes"`
	} `json:"comments"`
}

// typeBot is the GraphQL type name of a bot account.
const typeBot = "Bot"

// ReviewThreads returns the review threads of a pull request with their comments. More threads than one page, or a failed read, is a refusal.
// A thread of more than 100 comments holds the first 100 and More is true: the read is not refused for it.
func (f *Forge) ReviewThreads(ctx context.Context, pr int) ([]model.Thread, error) {
	base := fmt.Sprintf("cannot read the review threads of pull request %d", pr)

	pull, err := readHeld[threadPull](ctx, f, pr, threadsStart+threadsEnd, threadsStart+reviewPush+threadsEnd, base)
	if err != nil {
		return nil, err
	}

	if pull == nil || pull.Threads == nil {
		return nil, forge.Refuse("%s: the answer holds none", base)
	}

	more := fmt.Sprintf("pull request %d has %d review threads, more than one page; the rest are unknown, not resolved", pr, pull.Threads.TotalCount)
	if err := fullPage(pull.Threads.Nodes, pull.Threads.TotalCount, base, "thread list", more); err != nil {
		return nil, err
	}

	return f.marked(pull.authored(pr, f.trusted), pull.Threads.threads(f.trusted)), nil
}

// marked sets Aside on each thread that the setting of the merge holders sets aside.
func (f *Forge) marked(author model.Authored, threads []model.Thread) []model.Thread {
	for i := range threads {
		threads[i].Aside = f.holders.SetsThreadAside(author, threads[i])
	}

	return threads
}

// threadRows is the page of threads that the thread query lists.
type threadRows struct {
	TotalCount int         `json:"totalCount"`
	Nodes      []threadRow `json:"nodes"`
}

// threads is the thread of the model for each row, in the order of the page.
func (p threadRows) threads(trusted model.TrustedAuthors) []model.Thread {
	threads := make([]model.Thread, len(p.Nodes))
	for i, row := range p.Nodes {
		threads[i] = row.thread(trusted)
	}

	return threads
}

// thread is the thread of the model: the comments in order.
func (r threadRow) thread(trusted model.TrustedAuthors) model.Thread {
	thread := model.Thread{ID: r.ID, Resolved: r.IsResolved, More: r.Comments.TotalCount > len(r.Comments.Nodes), Comments: []model.ThreadNote{}}
	if r.Path != nil {
		thread.Path = *r.Path
	}

	if r.Line != nil {
		thread.Line = *r.Line
	}

	for _, node := range r.Comments.Nodes {
		note := noteOf(node.Author, node.AuthorAssociation, node.canPush(), trusted)
		note.Text, note.URL, note.CreatedAt = node.Body, node.URL, node.CreatedAt

		thread.Comments = append(thread.Comments, note)
	}

	return thread
}

// sorted marks each approval that the setting of the merge holders sets aside. The list of the reviews does not say who can push, so with the setting on and an approval in the list it reads the last review of each account too.
// An account that this read does not show holds, and a failed read is an error.
func (f *Forge) sorted(ctx context.Context, pr int, reviews []model.Review) ([]model.Review, error) {
	approves := func(review model.Review) bool { return review.State == model.ReviewApproved }
	if f.holders != model.HoldersRelated || !slices.ContainsFunc(reviews, approves) {
		return reviews, nil
	}

	pull, err := f.latestReviews(ctx, pr)
	if err != nil {
		return nil, err
	}

	author := pull.authored(pr, f.trusted)

	for i, review := range reviews {
		reviews[i].Aside = approves(review) && slices.ContainsFunc(pull.Latest.Nodes, func(node reviewNode) bool {
			return node.Author.Account == review.User && f.holders.SetsAside(author, node.by(f.trusted))
		})
	}

	return reviews, nil
}

// UnresolvedThreads returns the review threads that hold the merge: the open part of ReviewThreads, without the threads that the project sets aside.
func (f *Forge) UnresolvedThreads(ctx context.Context, pr int) ([]model.ReviewThread, error) {
	threads, err := f.ReviewThreads(ctx, pr)
	if err != nil {
		return nil, err
	}

	return forge.OpenThreads(threads), nil
}

func unresolved(nodes []threadNode) []model.ReviewThread {
	open := []model.ReviewThread{}

	for _, node := range nodes {
		if node.IsResolved {
			continue
		}

		thread := model.ReviewThread{Path: node.Path, Line: node.Line}
		if len(node.Comments.Nodes) > 0 {
			thread.First = &node.Comments.Nodes[0]
		}

		open = append(open, thread)
	}

	return open
}

type closingNode struct {
	Number     int `json:"number"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
}

type closingPage struct {
	TotalCount int           `json:"totalCount"`
	Nodes      []closingNode `json:"nodes"`
}

type closingAnswer struct {
	Data *struct {
		Repository *closingRepository `json:"repository"`
	} `json:"data"`
}

type closingRepository struct {
	DefaultBranchRef *struct {
		Name string `json:"name"`
	} `json:"defaultBranchRef"`
	PullRequest *struct {
		BaseRefName    *string `json:"baseRefName"`
		BaseRepository *struct {
			NameWithOwner string `json:"nameWithOwner"`
		} `json:"baseRepository"`
		Closing *closingPage `json:"closingIssuesReferences"`
		Body    string       `json:"body"`
		Commits struct {
			TotalCount int `json:"totalCount"`
			Nodes      []struct {
				Commit struct {
					Message string `json:"message"`
				} `json:"commit"`
			} `json:"nodes"`
		} `json:"commits"`
	} `json:"pullRequest"`
}

// repository returns the repository of the answer when it holds a pull request with an issue list, and nil otherwise.
func (a closingAnswer) repository() *closingRepository {
	if a.Data == nil || a.Data.Repository == nil || a.Data.Repository.PullRequest == nil || a.Data.Repository.PullRequest.Closing == nil {
		return nil
	}

	return a.Data.Repository
}

// ClosingRefs reads, in one call, what the scope check needs: the issues that merging a pull request closes, the base branch of the pull request and the default branch of the repository.
// For a pull request into the default branch, the issues are GitHub's list: the keywords of the body and the issues linked in the sidebar.
// GitHub lists none for any other base, so the keywords of the body and of the commit messages stand in.
// An issue is kept when its repository is the base repository of the same answer, so a renamed repository still works.
// More issues than one page, a list whose every issue is dropped, or a failed read, is a refusal.
func (f *Forge) ClosingRefs(ctx context.Context, pr int) (model.ClosingRefs, error) {
	base := fmt.Sprintf("cannot read the issues that pull request %d closes", pr)

	done := f.graphql(ctx, pr, closingQuery)
	if done.ExitCode != 0 {
		return model.ClosingRefs{}, refused(done, "%s", base)
	}

	answer, err := model.Decode[closingAnswer](cmdGraphQL, done.Stdout)
	if err != nil {
		return model.ClosingRefs{}, forge.Refusal(base, err)
	}

	repository := answer.repository()
	if repository == nil {
		return model.ClosingRefs{}, forge.Refuse("%s: the answer holds none", base)
	}

	return closingRefsOf(repository, pr, base)
}

// closingRefsOf checks the answer and builds the refs. It refuses a list of more than one page, an answer with no base repository,
// and a non-empty list in which no issue names its repository.
func closingRefsOf(repository *closingRepository, pr int, base string) (model.ClosingRefs, error) {
	issues, elsewhere, err := listedIssues(repository, pr, base)
	if err != nil {
		return model.ClosingRefs{}, err
	}

	refs := model.ClosingRefs{Issues: issues, Elsewhere: elsewhere, BaseBranch: repository.baseBranch(), DefaultBranch: repository.defaultBranch()}
	if refs.BaseBranch == "" || refs.DefaultBranch == "" || refs.BaseBranch == refs.DefaultBranch {
		return refs, nil
	}

	refs.Issues, refs.Elsewhere, err = keywordIssues(repository, pr, base)
	if err != nil {
		return model.ClosingRefs{}, err
	}

	return refs, nil
}

// listedIssues returns the issues of the list of GitHub: the ones in the base repository, and the ones in another repository as full references.
func listedIssues(repository *closingRepository, pr int, base string) ([]int, []model.IssueRef, error) {
	page, baseRepository := repository.PullRequest.Closing, repository.PullRequest.BaseRepository

	more := fmt.Sprintf("pull request %d closes %d issues, more than one page; the rest are unknown", pr, page.TotalCount)
	if err := fullPage(page.Nodes, page.TotalCount, base, "issue list", more); err != nil {
		return nil, nil, err
	}

	if baseRepository == nil {
		return nil, nil, forge.Refuse("%s: the answer holds no base repository", base)
	}

	issues, elsewhere := splitNodes(page.Nodes, baseRepository.NameWithOwner)
	if len(issues) == 0 && len(elsewhere) == 0 && len(page.Nodes) > 0 {
		return nil, nil, forge.Refuse("pull request %d lists %d closing issues, and none names its repository; the answer cannot be trusted", pr, len(page.Nodes))
	}

	return issues, elsewhere, nil
}

// keywordIssues reads the issues that a pull request into a base other than the default branch closes by keyword. GitHub lists none for such a pull request,
// so the keywords of the body and of the commit messages stand in. A keyword for another repository gives a full reference. A cut commit list is a refusal.
func keywordIssues(repository *closingRepository, pr int, base string) ([]int, []model.IssueRef, error) {
	pull := repository.PullRequest

	more := fmt.Sprintf("pull request %d has %d commits, more than one page; their messages are unknown", pr, pull.Commits.TotalCount)
	if err := fullPage(pull.Commits.Nodes, pull.Commits.TotalCount, base, "commit list", more); err != nil {
		return nil, nil, err
	}

	texts := []string{pull.Body}
	for _, node := range pull.Commits.Nodes {
		texts = append(texts, node.Commit.Message)
	}

	own, elsewhere := keywordRefs(strings.Join(texts, "\n"), pull.BaseRepository.NameWithOwner)

	return own, elsewhere, nil
}

// keywordRefs returns the issues that the closing keywords of a text name: the ones of the repository as numbers, and the ones of another repository as full references.
// Both are sorted and without a repeat, and neither is nil.
func keywordRefs(text, repository string) ([]int, []model.IssueRef) {
	var split closed

	for _, ref := range closing.References(text) {
		owner, digits, _ := strings.Cut(ref, "#")
		if number, err := strconv.Atoi(digits); err == nil {
			split.add(owner, number, repository)
		}
	}

	slices.Sort(split.own)
	split.own = slices.Compact(split.own)

	return split.result()
}

// closed holds the issues that a pull request closes, split into the issues of its own repository and the issues of other repositories.
type closed struct {
	own       []int
	elsewhere []model.IssueRef
}

// add puts an issue in the own list when its repository is the home repository, or is empty. Any other repository gives a full reference.
func (c *closed) add(repository string, number int, home string) {
	if repository == "" || strings.EqualFold(repository, home) {
		c.own = append(c.own, number)

		return
	}

	c.elsewhere = append(c.elsewhere, model.ElsewhereIssue(repository, number))
}

// result returns the own numbers and the references of other repositories, the references sorted and without a repeat. Neither is nil.
func (c closed) result() ([]int, []model.IssueRef) {
	own, elsewhere := append([]int{}, c.own...), append([]model.IssueRef{}, c.elsewhere...)
	slices.SortFunc(elsewhere, model.CompareIssues)

	return own, slices.Compact(elsewhere)
}

// baseBranch is the base branch of the pull request, or empty when the answer holds null.
func (r *closingRepository) baseBranch() string {
	if r.PullRequest.BaseRefName == nil {
		return ""
	}

	return *r.PullRequest.BaseRefName
}

// defaultBranch is the default branch of the repository, or empty when the answer holds null.
func (r *closingRepository) defaultBranch() string {
	if r.DefaultBranchRef == nil {
		return ""
	}

	return r.DefaultBranchRef.Name
}

// splitNodes splits the issues of the list of GitHub into the issues of the repository and the issues of other repositories.
// An issue of another repository has a number of its own, so it gets a full reference. A node that names no repository is left out.
func splitNodes(nodes []closingNode, repository string) ([]int, []model.IssueRef) {
	var split closed

	for _, node := range nodes {
		if named := node.Repository.NameWithOwner; named != "" {
			split.add(named, node.Number, repository)
		}
	}

	return split.result()
}

// StackID returns the native stack a pull request belongs to, or an empty string when it is in none.
func (f *Forge) StackID(ctx context.Context, pr int) (string, error) {
	base := fmt.Sprintf("cannot read the stack of pull request %d", pr)

	pull, err := readPull[struct {
		Stack *struct {
			ID string `json:"id"`
		} `json:"stack"`
	}](ctx, f, pr, stackQuery, base)
	if err != nil {
		return "", err
	}

	switch {
	case pull == nil:
		return "", forge.Refuse("%s: no such pull request", base)
	case pull.Stack == nil:
		return "", nil
	}

	return pull.Stack.ID, nil
}

// associationAnswer is the answer of associationQuery: the issue or the pull request with the number, or null when the repository has none.
type associationAnswer struct {
	Data *struct {
		Repository *struct {
			Node *struct {
				Author            model.Account `json:"author"`
				AuthorAssociation string        `json:"authorAssociation"`
			} `json:"issueOrPullRequest"`
		} `json:"repository"`
	} `json:"data"`
}

// Association reads the author of the issue or pull request with the number and how the account stands to the repository. A missing number or an unknown value is a refusal.
// An author with no number, as an account that is gone, is never one that the project lists.
func (f *Forge) Association(ctx context.Context, number int) (model.Authored, error) {
	base := fmt.Sprintf("cannot read who wrote issue or pull request #%d", number)

	done := f.graphql(ctx, number, associationQuery)
	if done.ExitCode != 0 {
		return model.Authored{}, refused(done, "%s", base)
	}

	answer, err := model.Decode[associationAnswer](cmdGraphQL, done.Stdout)
	if err != nil {
		return model.Authored{}, forge.Refusal(base, err)
	}

	association, err := answer.association(base)
	if err != nil {
		return model.Authored{}, err
	}

	author := answer.Data.Repository.Node.Author

	return model.Authored{Number: number, Association: association, Account: author, Listed: f.trusted.Lists(author)}, nil
}

// association is the value of the answer. An answer with no issue or pull request, and a value that the forge does not list, are refusals that start with base.
func (a associationAnswer) association(base string) (model.Association, error) {
	if a.Data == nil || a.Data.Repository == nil || a.Data.Repository.Node == nil {
		return "", forge.Refuse("%s: no such issue or pull request", base)
	}

	association, err := model.ParseAssociation(a.Data.Repository.Node.AuthorAssociation)
	if err != nil {
		return "", forge.Refuse("%s: %v", base, err)
	}

	return association, nil
}
