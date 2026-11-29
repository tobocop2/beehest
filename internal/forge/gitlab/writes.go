package gitlab

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// draftPrefix is the title prefix that makes a merge request a draft. GitLab reads it with its brackets or its colon.
const draftPrefix = "Draft: "

// draftMarker matches every draft marker at the start of a title, so a title with the marker twice is a draft no more once it is removed.
var draftMarker = regexp.MustCompile(`(?i)^(\s*(\[draft\]|\(draft\)|draft:))+\s*`)

// created is the answer of the creation of a merge request.
type created struct {
	IID int `json:"iid"`
}

// CreatePR opens a draft merge request, with the label when the request names one, and returns its number. GitLab has no draft flag on creation, so the title carries the prefix.
func (f *Forge) CreatePR(ctx context.Context, req model.NewPull) (int, error) {
	fields := []string{"source_branch=" + req.Head, "target_branch=" + req.Base, "title=" + draftPrefix + req.Title, "description=" + req.Body}
	if req.Label != "" {
		fields = append(fields, "labels="+req.Label)
	}

	out, err := f.do(ctx, call{method: methodPost, path: f.projectPath("/merge_requests"), fields: fields})
	if err != nil {
		return 0, refuse(err, "cannot open a pull request from %s into %s", req.Head, req.Base)
	}

	answer, err := model.Decode[created](cmdAPI+" merge_requests", out)
	if err != nil {
		return 0, forge.Refusal("cannot read the number of the new pull request", err)
	}

	return answer.IID, nil
}

// SetDraft makes a merge request a draft, or marks it ready, by its title. A merge request that is already in the state changes nothing.
func (f *Forge) SetDraft(ctx context.Context, pr int, draft bool) error {
	mr, err := f.getMergeRequest(ctx, pr)
	if err != nil {
		return refuse(err, "cannot read pull request %d", pr)
	}

	if draft == (mr.Draft != nil && *mr.Draft) {
		return nil
	}

	title := draftMarker.ReplaceAllString(mr.Title, "")
	if draft {
		title = draftPrefix + title
	}

	if err := f.send(ctx, methodPut, f.mergeRequestPath(pr, ""), "title="+title); err != nil {
		return refuse(err, "cannot change the draft state of pull request %d", pr)
	}

	return nil
}

// MergePR merges a merge request, and only if its head is still sha. A pin that is not a full 40-character commit id is refused before any call,
// because GitLab merges unpinned when the pin is empty.
func (f *Forge) MergePR(ctx context.Context, pr int, sha string) error {
	if !commitID.MatchString(sha) {
		return forge.Refuse("cannot merge pull request %d without the full commit id of its head", pr)
	}

	if err := f.send(ctx, methodPut, f.mergeRequestPath(pr, "/merge"), "sha="+sha); err != nil {
		return refuse(err, "cannot merge pull request %d", pr)
	}

	return nil
}

// CreateBranch makes a branch at the commit. An existing branch is an error from the forge.
func (f *Forge) CreateBranch(ctx context.Context, name, sha string) error {
	if err := f.send(ctx, methodPost, f.projectPath("/repository/branches"), "branch="+name, "ref="+sha); err != nil {
		return refuse(err, "cannot create the branch %s", name)
	}

	return nil
}

// SetBase retargets a merge request onto another branch.
func (f *Forge) SetBase(ctx context.Context, pr int, base string) error {
	if err := f.send(ctx, methodPut, f.mergeRequestPath(pr, ""), "target_branch="+base); err != nil {
		return refuse(err, "cannot set the base of pull request %d to %s", pr, base)
	}

	return nil
}

func notAuthor(format string, args ...any) *model.NotAuthorError {
	return &model.NotAuthorError{Reason: fmt.Sprintf(format, args...)}
}

// requireAuthor refuses unless the author of the merge request is the account of the token. An author or a token account that cannot be read refuses too.
func (f *Forge) requireAuthor(ctx context.Context, pr int) error {
	mr, err := f.getMergeRequest(ctx, pr)
	if err != nil {
		return notAuthor("cannot read its author: %v", err)
	}

	self, err := read[user](ctx, f, "user")
	if err != nil || self.Username == "" {
		return notAuthor("cannot read the account of the token, so its author %q cannot be compared", mr.Author.Username)
	}

	if !strings.EqualFold(mr.Author.Username, self.Username) {
		return notAuthor("its author is %q, not the owner", mr.Author.Username)
	}

	return nil
}

// SetBody replaces the description of a merge request that the owner wrote: it is the only write of a body, so no caller can skip the author check.
func (f *Forge) SetBody(ctx context.Context, pr int, body string) error {
	if err := f.requireAuthor(ctx, pr); err != nil {
		return err
	}

	if err := f.send(ctx, methodPut, f.mergeRequestPath(pr, ""), "description="+body); err != nil {
		return refuse(err, "cannot set the body of pull request %d", pr)
	}

	return nil
}
