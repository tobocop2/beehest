package merge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// fields are what the first read asks for: every fact the guards decide on, in one call.
func fields() []string {
	return []string{"state", "isDraft", "headRefName", "mergeable", "files", "commits", "body", "author", "labels"}
}

// ownWork is guard 0. It reads the pull request once and refuses work of ours: the author of the pull request, or any author
// of any commit, whose login or address is an owner login, an owner address or the login of a runner. Case does not count.
// Only an approval that the merge reads itself lifts it (see approve), and it runs before any other read, so a refused pull request has had no write.
// When the owner lands, it makes the same reads for the later guards and refuses no owner.
func (a *attempt) ownWork() *refusal {
	if !named(a.req.OwnLogins) || !named(a.req.OwnEmails) {
		return refuse("REFUSE: the owner logins and the owner addresses must both be set, and none may be empty. They tell beehest which work is its own, and beehest does not merge its own work without an approval.")
	}

	if stop := a.read(); stop != nil {
		return stop
	}

	a.readWriter()

	if a.lander == ownerLands {
		return nil
	}

	return a.unapproved()
}

// unapproved refuses work of ours that has no approval, and keeps the approval that it finds.
func (a *attempt) unapproved() *refusal {
	who, role := owner(a.view, a.committers, ourNames(a.ownLogins(), a.req.OwnEmails, a.req.Runners))
	if stop := a.approve(who != ""); stop != nil || who == "" || a.approval.Head != "" {
		return stop
	}

	return ownRefusal(
		fmt.Sprintf("REFUSE: #%d holds work of %s (%s). beehest does not merge its own work without an approval.", a.req.PR, who, role),
		"        The owner merges it in the forge, or a person answers `approve <head>` to wait(name = \"approve-<item>\", to = [...], via = <pr>), or the owner, a member or a collaborator approves the head in the forge.",
	)
}

// readWriter reads the login of the writer role, which is an own login: it makes a pull request ours, and it may not approve.
// A read that fails leaves the login empty and keeps the error. Only work of ours needs the login (see approve), so a failed read stops nothing else:
// an app token cannot read the account that it posts as.
func (a *attempt) readWriter() {
	if a.req.Writer != nil {
		a.writer, a.writerErr = a.req.Writer(a.ctx)
	}
}

// ownLogins are the logins of the owner and the login of the writer role, which is an own login too.
func (a *attempt) ownLogins() []string {
	return append([]string{a.writer}, a.req.OwnLogins...)
}

// approve looks for an approval of the head and keeps it for the poster. The answers come from the request; the reviews come from the forge.
// Reviews that cannot be read stop work of ours. For other work the guard that reads the approving commits refuses the same read later.
// A writer login that cannot be read stops work of ours too, because the writer could approve its own work.
func (a *attempt) approve(own bool) *refusal {
	if own && a.writerErr != nil {
		return refuse(fmt.Sprintf("REFUSE: the login of the account that posts for beehest could not be read, so the approvers of #%d cannot be told from it.", a.req.PR)).detailed(a.writerErr.Error())
	}

	reviews, err := a.forge.Reviews(a.ctx, a.req.PR)
	if err != nil {
		if !own {
			return nil
		}

		return refuse(fmt.Sprintf("REFUSE: the reviews of #%d could not be read, so an approval of its head cannot be found.", a.req.PR)).failedRead(err).detailed(err.Error())
	}

	excluded := Excluded(a.view, a.committers, slices.Concat(a.ownLogins(), a.req.OwnEmails, a.req.Runners))
	a.approval, _ = FindApproval(a.req.Gated, a.req.Answered, reviews, excluded)

	return nil
}

// named is true when the list has an entry and no entry is empty.
func named(names []string) bool {
	return len(names) > 0 && !slices.Contains(names, "")
}

func ownRefusal(lines ...string) *refusal {
	return &refusal{stop: OwnWork, lines: lines}
}

// read makes the first read and reads the forge's own counts. A commit list shorter than the count is refused, because a commit of ours could hide in the rest.
// The count of files is kept for the scope guard.
func (a *attempt) read() *refusal {
	if stop := a.readFirst(); stop != nil {
		return stop
	}

	view := a.view

	commits, files, err := a.forge.PullCounts(a.ctx, a.req.PR)
	if err != nil {
		return ownRefusal(fmt.Sprintf("REFUSE: the commits of #%d cannot be counted, so work of ours cannot be ruled out.", a.req.PR)).failedRead(err)
	}

	if commits > len(view.Commits) {
		return ownRefusal(fmt.Sprintf("REFUSE: the list of commits is incomplete for #%d (%d read, %d in the forge), so work of ours cannot be ruled out.",
			a.req.PR, len(view.Commits), commits))
	}

	a.files = files

	return a.readCommitters(commits)
}

// readFirst makes the first read of the fields and the typed read of the state, head and base that the state guard decides on. A failed read is an unread state.
func (a *attempt) readFirst() *refusal {
	view, err := a.forge.PRView(a.ctx, a.req.PR, a.asked()...)
	if err != nil {
		return refuse(fmt.Sprintf("REFUSE: cannot read #%d for its state", a.req.PR)).failedRead(err)
	}

	a.view = view

	facts, err := pins(a.ctx, a.forge, a.req.PR)
	if err != nil {
		return refuse(fmt.Sprintf("REFUSE: cannot read #%d for its state", a.req.PR)).failedRead(err)
	}

	a.facts = facts

	return nil
}

// pins makes the typed read. A read that lacks the state, the head or the base is no failed read: the facts it did give go on to the guards, which refuse on the empty value.
func pins(ctx context.Context, forge Pins, pr int) (model.PullFacts, error) {
	facts, err := model.WithoutListRefusals(forge.PullRead(ctx, pr))

	var hole *model.IncompletePull
	if errors.As(err, &hole) {
		return hole.Facts, nil
	}

	return facts, err
}

// readCommitters reads the committer of each commit. The commit list of the first read names only authors.
// A list shorter than the count is refused, because a commit of ours could hide in the rest.
func (a *attempt) readCommitters(commits int) *refusal {
	committers, err := a.forge.Committers(a.ctx, a.req.PR)
	if err != nil {
		return ownRefusal(fmt.Sprintf("REFUSE: the committers of #%d cannot be read, so work of ours cannot be ruled out.", a.req.PR)).failedRead(err)
	}

	if commits > len(committers) {
		return ownRefusal(fmt.Sprintf("REFUSE: the list of committers is incomplete for #%d (%d read, %d in the forge), so work of ours cannot be ruled out.",
			a.req.PR, len(committers), commits))
	}

	a.committers = committers

	return nil
}

// ourNames returns the logins and the addresses that mark work as ours, in lower case.
func ourNames(logins, emails, runners []string) map[string]bool {
	own := map[string]bool{}

	for _, name := range slices.Concat(logins, emails, runners) {
		if name != "" {
			own[strings.ToLower(name)] = true
		}
	}

	return own
}

// IsOwn reports whether the name is one of the logins, with the case rule of the own-work guard: forge logins ignore case. An empty name is never own.
func IsOwn(name string, logins []string) bool {
	return ours(ourNames(logins, nil, nil), name) != ""
}

// owner returns the first login or address of the pull request that is ours, and whose it is.
// It looks at the author of the pull request, the authors of the commits, then the committers.
func owner(view model.PullRequest, committers []model.Committer, own map[string]bool) (who, role string) {
	if name := ours(own, view.Author.Login); name != "" {
		return name, "the author of the pull request"
	}

	for _, commit := range view.Commits {
		for _, author := range commit.Authors {
			if name := ours(own, author.Login, author.Email); name != "" {
				return name, "the author of a commit"
			}
		}
	}

	for _, committer := range committers {
		if name := ours(own, committer.Login, committer.Email); name != "" {
			return name, "the committer of a commit"
		}
	}

	return "", ""
}

// ours returns the first of the names that is ours, or an empty text. An empty name is never ours.
func ours(own map[string]bool, names ...string) string {
	for _, name := range names {
		if name != "" && own[strings.ToLower(name)] {
			return name
		}
	}

	return ""
}
