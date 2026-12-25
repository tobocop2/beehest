package github

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// workflowScope is the scope of a token that can change the workflow files of a repository.
	workflowScope = "workflow"
	// githubHost is the host whose login the CI read asks about.
	githubHost = "github.com"
	// authLoggedIn is the state of an account whose token GitHub accepted.
	authLoggedIn  = "success"
	cmdAuthStatus = "gh auth status"
)

var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// workflowRefusal is the text of GitHub's refusal of a push that changes a workflow file without the workflow permission.
const workflowRefusal = "create or update workflow"

// denied reports whether GitHub refused the call because the account may not make it. GitHub also answers 403 for a rate limit, which passes by itself.
func denied(text string) bool {
	if strings.Contains(strings.ToLower(text), "rate limit") {
		return false
	}

	return strings.Contains(text, forbidden) || strings.Contains(text, "Resource not accessible") || strings.Contains(text, "does not have the correct permissions")
}

// refused returns the refusal of a failed call. It keeps the first line of what gh printed as the detail, and marks a workflow permission refusal.
func refused(done model.CommandResult, format string, args ...any) *forge.Error {
	refusal := forge.Refuse(format, args...)
	refusal.Detail = ofTool(firstLine(done.Stderr))

	if strings.Contains(done.Stderr, workflowRefusal) {
		refusal.Err = forge.ErrWorkflowPermission
	}

	return refusal
}

// ofTool names gh at the start of a line that does not name it yet, such as the line of a wrapper script. An empty line stays empty.
func ofTool(line string) string {
	if line == "" || strings.HasPrefix(line, Tool+":") {
		return line
	}

	return Tool + ": " + line
}

// maxDetail is the most bytes of a gh line that an error keeps.
const maxDetail = 200

// firstLine returns the first non-blank line of the text, trimmed and cut to maxDetail bytes at a character boundary.
func firstLine(text string) string {
	for line := range strings.Lines(text) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return cut(trimmed)
		}
	}

	return ""
}

// cut returns the line, or its first maxDetail bytes with an ellipsis when it is longer.
// The cut moves back to the start of a character, at most utf8.UTFMax-1 bytes. A line with no character start in that span is not valid text, and the cut stays at maxDetail.
func cut(line string) string {
	if len(line) <= maxDetail {
		return line
	}

	end := maxDetail
	for end > maxDetail-utf8.UTFMax && !utf8.RuneStart(line[end]) {
		end--
	}

	if !utf8.RuneStart(line[end]) {
		end = maxDetail
	}

	return line[:end] + "..."
}

// MergePR merges a pull request with a merge commit, and only if its head is still sha.
// A pin that is not a full 40-character commit id is refused before gh runs, because gh merges unpinned when the pin is empty.
func (f *Forge) MergePR(ctx context.Context, pr int, sha string) error {
	return f.merge(ctx, pr, sha, nil)
}

// MergeAndDeleteBranch merges a pull request as MergePR does and deletes its head branch, so GitHub moves each open child onto the base.
// The call names the repository, so gh deletes the branch on the remote only and never a local one. GitHub merges first: a failed delete can leave a merged pull request and an error.
func (f *Forge) MergeAndDeleteBranch(ctx context.Context, pr int, sha string) error {
	return f.merge(ctx, pr, sha, []string{"--delete-branch"})
}

// merge runs the merge call with the flags that the caller adds. It refuses a pin that is not a full commit id before gh runs.
func (f *Forge) merge(ctx context.Context, pr int, sha string, flags []string) error {
	if !commitID.MatchString(sha) {
		return forge.Refuse("cannot merge pull request %d without the full commit id of its head", pr)
	}

	args := append([]string{argPR, argMerge, strconv.Itoa(pr), argRepo, f.repo, "--merge", "--match-head-commit", sha}, flags...)

	done := f.run.Run(ctx, args)
	if done.ExitCode != 0 {
		return refused(done, "cannot merge pull request %d", pr)
	}

	return nil
}

// AutoMergePR asks GitHub to merge a pull request with a merge commit once its requirements pass, and only if its head is still sha.
// GitHub holds the queued merge and drops it when the head moves. The call returns when GitHub accepts the request; the pull request may merge later.
// The pin rule of MergePR applies.
func (f *Forge) AutoMergePR(ctx context.Context, pr int, sha string) error {
	if !commitID.MatchString(sha) {
		return forge.Refuse("cannot queue the merge of pull request %d without the full commit id of its head", pr)
	}

	done := f.run.Run(ctx, []string{argPR, argMerge, strconv.Itoa(pr), argRepo, f.repo, "--merge", "--auto", "--match-head-commit", sha})
	if done.ExitCode != 0 {
		return refused(done, "cannot queue the merge of pull request %d", pr)
	}

	return nil
}

// DisableAutoMergePR turns off the queued merge of a pull request. It succeeds when none is armed.
// GitHub checks the expected head only when it enables the queued merge, and keeps it armed after a push by a user with write access,
// so the caller turns it off when the head is not the gated one.
func (f *Forge) DisableAutoMergePR(ctx context.Context, pr int) error {
	done := f.run.Run(ctx, []string{argPR, argMerge, strconv.Itoa(pr), argRepo, f.repo, "--disable-auto"})
	if done.ExitCode != 0 {
		return refused(done, "cannot turn off the queued merge of pull request %d", pr)
	}

	return nil
}

// reviewEvents maps the events of a review to the words of the REST API.
func reviewEvents() map[model.ReviewEvent]string {
	return map[model.ReviewEvent]string{
		model.ReviewEventApprove:        "APPROVE",
		model.ReviewEventRequestChanges: "REQUEST_CHANGES",
		model.ReviewEventComment:        "COMMENT",
	}
}

// PostReview posts a review on a pull request and attaches it to the commit that review.SHA names, a full 40-character commit id. A short commit id and an event of no review are refused before gh runs.
// https://docs.github.com/en/rest/pulls/reviews#create-a-review-for-a-pull-request
func (f *Forge) PostReview(ctx context.Context, review model.NewReview) error {
	event, known := reviewEvents()[review.Event]

	switch {
	case !commitID.MatchString(review.SHA):
		return forge.Refuse("cannot review pull request %d without the full commit id of its head", review.PR)
	case !known:
		return forge.Refuse("cannot review pull request %d: %q is not an event of a review", review.PR, review.Event)
	}

	done := f.run.Run(ctx, []string{argAPI, "-X", argPost, "repos/" + f.repo + "/pulls/" + strconv.Itoa(review.PR) + "/reviews", "-f", "commit_id=" + review.SHA, "-f", "event=" + event, "-f", "body=" + review.Body})
	if done.ExitCode != 0 {
		return refused(done, "cannot review pull request %d", review.PR)
	}

	return nil
}

// CanWriteCI answers from the scopes of the active account on github.com, read as JSON: yes when they hold the workflow scope, in any case, and no when
// they do not. gh leaves the scopes out when GitHub shows none, as for a fine-grained token, so that is unknown. Any answer it cannot read is an error.
func (f *Forge) CanWriteCI(ctx context.Context) (model.CIWrite, error) {
	done := f.run.Run(ctx, []string{"auth", "status", "--active", "--hostname", githubHost, argJSON, "hosts"})
	if done.ExitCode != 0 {
		return model.CIWriteUnknown, refused(done, "%s exited with code %d", cmdAuthStatus, done.ExitCode)
	}

	status, err := model.Decode[authStatus](cmdAuthStatus, done.Stdout)
	if err != nil {
		return model.CIWriteUnknown, forge.Refusal("cannot parse the answer of "+cmdAuthStatus, err)
	}

	account, err := status.active()
	if err != nil {
		return model.CIWriteUnknown, forge.Refusal(err.Error(), err)
	}

	return account.write(), nil
}

// authStatus is the answer of `gh auth status --json hosts`: the accounts of each host.
type authStatus struct {
	Hosts map[string][]authAccount `json:"hosts"`
}

// authAccount is one account in the answer. Scopes is the X-OAuth-Scopes header of GitHub, a list split by commas, and empty when GitHub sends none.
type authAccount struct {
	State  string `json:"state"`
	Error  string `json:"error"`
	Active bool   `json:"active"`
	Scopes string `json:"scopes"`
}

// active returns the active account on github.com whose login GitHub accepted. No such account is an error that keeps what gh said.
func (s authStatus) active() (authAccount, error) {
	for _, account := range s.Hosts[githubHost] {
		if !account.Active {
			continue
		}

		if account.State != authLoggedIn {
			return authAccount{}, fmt.Errorf("the login to %s is in state %q: %s", githubHost, account.State, account.Error)
		}

		return account, nil
	}

	return authAccount{}, fmt.Errorf("gh shows no active account on %s", githubHost)
}

// write is the answer of the scopes of the account.
func (a authAccount) write() model.CIWrite {
	if strings.TrimSpace(a.Scopes) == "" {
		return model.CIWriteUnknown
	}

	for scope := range strings.SplitSeq(a.Scopes, ",") {
		if strings.EqualFold(strings.TrimSpace(scope), workflowScope) {
			return model.CIWriteYes
		}
	}

	return model.CIWriteNo
}

// Login returns the login of the active account: the account the review poll reads for. An empty answer is a refusal.
// It is a method of this backend only; the forge contract does not list it.
func (f *Forge) Login(ctx context.Context) (string, error) {
	login, err := f.text(ctx, []string{argAPI, "user", argJQ, ".login"}, "cannot read the login of the active account")
	if err != nil {
		return "", err
	}

	if strings.TrimSpace(login) == "" {
		return "", forge.Refuse("the active account has no login")
	}

	return strings.TrimSpace(login), nil
}

// CreateBranch makes a branch at the commit. An existing branch is an error from the forge.
func (f *Forge) CreateBranch(ctx context.Context, branch, sha string) error {
	done := f.run.Run(ctx, []string{argAPI, "-X", argPost, "repos/" + f.repo + "/git/refs", "-f", "ref=refs/heads/" + branch, "-f", "sha=" + sha})
	if done.ExitCode != 0 {
		return refused(done, "cannot create the branch %s", branch)
	}

	return nil
}

// SetBase retargets a pull request onto another branch.
func (f *Forge) SetBase(ctx context.Context, pr int, base string) error {
	done := f.run.Run(ctx, []string{argPR, argEdit, strconv.Itoa(pr), argRepo, f.repo, "--base", base})
	if done.ExitCode != 0 {
		return refused(done, "cannot set the base of pull request %d to %s", pr, base)
	}

	return nil
}

// notAuthor returns the refusal of a body write because the pull request is not the work of the owner.
func notAuthor(format string, args ...any) *model.NotAuthorError {
	return &model.NotAuthorError{Reason: fmt.Sprintf(format, args...)}
}

// requireAuthor refuses unless the author of the pull request is the login of the token that the forge command line uses.
// An author or a token login that cannot be read refuses too, so a failed read never lets a write through.
func (f *Forge) requireAuthor(ctx context.Context, pr int) error {
	view, err := f.PRView(ctx, pr, "author")
	if err != nil {
		return notAuthor("cannot read its author: %v", err)
	}

	self := f.run.Run(ctx, []string{argAPI, "user", "--jq", ".login"})
	login := strings.TrimSpace(self.Stdout)

	if self.ExitCode != 0 || login == "" {
		return notAuthor("cannot read the login of the token, so its author %q cannot be compared", view.Author.Login)
	}

	if !strings.EqualFold(view.Author.Login, login) {
		return notAuthor("its author is %q, not the owner", view.Author.Login)
	}

	return nil
}

// SetBody replaces the body of a pull request that the owner wrote: it is the only write of a body, so no caller can skip the author check.
// The body goes as one argument, so no word of it reads as a flag.
func (f *Forge) SetBody(ctx context.Context, pr int, body string) error {
	if err := f.requireAuthor(ctx, pr); err != nil {
		return err
	}

	done := f.run.Run(ctx, []string{argPR, argEdit, strconv.Itoa(pr), argRepo, f.repo, argBody, body})
	if done.ExitCode != 0 {
		return refused(done, "cannot set the body of pull request %d", pr)
	}

	return nil
}

// SetTitle replaces the title of a pull request that the owner wrote: it is the only write of a title, so no caller can skip the author check.
// The title goes as one argument, so no word of it reads as a flag.
func (f *Forge) SetTitle(ctx context.Context, pr int, title string) error {
	if err := f.requireAuthor(ctx, pr); err != nil {
		return err
	}

	done := f.run.Run(ctx, []string{argPR, argEdit, strconv.Itoa(pr), argRepo, f.repo, "--title", title})
	if done.ExitCode != 0 {
		return refused(done, "cannot set the title of pull request %d", pr)
	}

	return nil
}

// resolveMutation resolves one review thread by its node id. The answer holds the thread with its state.
const resolveMutation = "mutation($t:ID!){resolveReviewThread(input:{threadId:$t}){thread{id isResolved}}}"

// resolveAnswer is the answer of the mutation.
type resolveAnswer struct {
	Data *struct {
		Resolved *struct {
			Thread *struct {
				ID         string `json:"id"`
				IsResolved bool   `json:"isResolved"`
			} `json:"thread"`
		} `json:"resolveReviewThread"`
	} `json:"data"`
}

// ResolveThread resolves the review thread of a pull request that has the id. It reads the threads first, so an id that is no thread of the pull request writes nothing,
// and a thread that is resolved already gives changed false and writes nothing. The answer must name the thread as resolved.
func (f *Forge) ResolveThread(ctx context.Context, pr int, thread string) (changed bool, err error) {
	open, err := f.openThread(ctx, pr, thread)
	if err != nil || !open {
		return false, err
	}

	if err := f.resolveOnForge(ctx, pr, thread); err != nil {
		return false, err
	}

	return true, nil
}

// resolveOnForge sends the resolve of the thread and checks that the answer shows the thread as resolved.
func (f *Forge) resolveOnForge(ctx context.Context, pr int, thread string) error {
	base := fmt.Sprintf("cannot resolve thread %s of pull request %d", thread, pr)

	done := f.run.Run(ctx, []string{argAPI, argGraphQL, flagRaw, "t=" + thread, flagRaw, "query=" + resolveMutation})
	if done.ExitCode != 0 {
		return refused(done, "%s", base)
	}

	answer, err := model.Decode[resolveAnswer](cmdGraphQL, done.Stdout)
	if err != nil {
		return forge.Refusal(base, err)
	}

	return answer.check(thread, base)
}

// openThread reads the threads of the pull request and reports whether the thread is open. A thread that the pull request lacks is a refusal.
func (f *Forge) openThread(ctx context.Context, pr int, thread string) (bool, error) {
	threads, err := f.ReviewThreads(ctx, pr)
	if err != nil {
		return false, err
	}

	index := slices.IndexFunc(threads, func(known model.Thread) bool { return known.ID == thread })
	if index < 0 {
		return false, forge.Refuse("pull request %d has no review thread %s", pr, thread)
	}

	return !threads[index].Resolved, nil
}

// check refuses an answer that does not name the thread as resolved.
func (a resolveAnswer) check(thread, base string) error {
	if a.Data == nil || a.Data.Resolved == nil || a.Data.Resolved.Thread == nil || a.Data.Resolved.Thread.ID != thread || !a.Data.Resolved.Thread.IsResolved {
		return forge.Refuse("%s: the answer does not show the thread as resolved", base)
	}

	return nil
}
