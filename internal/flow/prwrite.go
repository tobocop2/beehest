package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.starlark.net/starlark"

	forgepkg "github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// prComment adds a comment to the pull request of the item. The key makes the call safe to repeat: the same key on the same pull request adds one comment.
// The forge reads the comments of the pull request before it posts, so a crash between the post and the step record does not post twice.
func (s *script) prComment(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := commentArguments(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	return s.durableWith("pr_comment", call.label, map[string]any{errorField: ""}, func(ctx context.Context, _ string) (stepResult, error) {
		number, err := s.writes().PRComment(ctx, s.in.Project, s.in.Item, call.pr, s.scoped(call.key), call.text)
		if err != nil && call.failure == string(workflow.FailureReturn) {
			return stepResult{Outputs: prCommentOutputs(0, s.e.redact(err.Error()))}, nil
		}

		return stepResult{Outputs: prCommentOutputs(number, "")}, err
	})
}

// commentCall is a pr_comment call after its arguments passed the checks. failure is a mode of workflow.FailureModes.
type commentCall struct {
	text, key, label, failure string
	pr                        int
}

// commentArguments unpacks the arguments of a pr_comment call and refuses a text that is empty or matches forbid_text, a pull request number below 0 and an unknown failure mode.
func commentArguments(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (commentCall, error) {
	call := commentCall{failure: string(workflow.FailureRaise)}

	rules, err := unpackPosting(b, args, kwargs, map[string]any{
		textKeyword: &call.text, keyKeyword: &call.key, nameKeyword: &call.label, prKeyword: &call.pr, failureKeyword: &call.failure,
	})
	if err != nil {
		return commentCall{}, err
	}

	err = errors.Join(workflow.NotEmpty(textKeyword, call.text), workflow.NotEmpty(keyKeyword, call.key), rules.refuse(postedText{textKeyword, call.text}))

	switch {
	case err != nil:
	case call.pr < 0:
		err = fmt.Errorf("pr_comment: pr is %d. Give the number of a pull request, or leave pr out to comment on the pull request of the item", call.pr)
	}

	return call, err
}

// prReview posts a review on the pull request of the item, or on the pull request pr, at the head that the workflow read. The key makes the call safe to repeat.
// The forge posts nothing when the pull request is not open or its head is not head, and the cause is ErrHeadMoved. With failure "return" the cause is the field error.
func (s *script) prReview(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := reviewArguments(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	return s.durableWith("pr_review", call.label, map[string]any{errorField: ""}, func(ctx context.Context, _ string) (stepResult, error) {
		number, err := s.postReview(ctx, call)
		if err != nil && ctx.Err() == nil && call.failure == string(workflow.FailureReturn) {
			return stepResult{Outputs: prReviewOutputs(0, s.e.redact(err.Error()))}, nil
		}

		return stepResult{Outputs: prReviewOutputs(number, "")}, err
	})
}

// posted is the answer of one try to post a review: the number of the pull request, or why nothing was posted.
type posted struct {
	number int
	err    error
}

// postReview posts the review of the call. It waits for a forge that still gives the head from before the push of the head of the call, and posts nothing in that time.
func (s *script) postReview(ctx context.Context, call reviewCall) (int, error) {
	req := ReviewRequest{Head: call.head, Event: model.ReviewEvent(call.event), Key: s.scoped(call.key), Text: call.text}
	want := pushedHead{project: s.in.Project, item: s.in.Item, head: call.head}

	got, late, err := settledRead(ctx, s.e, want, func(c context.Context) (headRead[posted], error) {
		number, err := s.writes().PRReview(c, s.in.Project, s.in.Item, call.pr, req)
		try := headRead[posted]{Value: posted{number: number, err: err}}

		var moved *forgepkg.HeadMovedError
		if errors.As(err, &moved) {
			try.Other = moved.Head
		}

		return try, nil
	})
	if late {
		return 0, errors.New(lateText(call.head, got.Other) + ". No review was posted")
	}

	return got.Value.number, cmp.Or(err, got.Value.err)
}

// reviewCall is a pr_review call after its arguments passed the checks. failure is a mode of workflow.FailureModes and event a word of workflow.ReviewEventWords.
type reviewCall struct {
	head, event, text, key, label, failure string
	pr                                     int
}

// reviewArguments unpacks the arguments of a pr_review call and refuses a head that is not a full commit id, an unknown event, a text that is empty or matches forbid_text,
// a pull request number below 0 and an unknown failure mode.
func reviewArguments(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (reviewCall, error) {
	call := reviewCall{failure: string(workflow.FailureRaise)}

	rules, err := unpackPosting(b, args, kwargs, map[string]any{
		headKeyword: &call.head, eventKeyword: &call.event, textKeyword: &call.text, keyKeyword: &call.key, nameKeyword: &call.label, prKeyword: &call.pr, failureKeyword: &call.failure,
	})
	if err != nil {
		return reviewCall{}, err
	}

	err = errors.Join(workflow.FullCommitID(headKeyword, call.head), workflow.NotEmpty(textKeyword, call.text), workflow.NotEmpty(keyKeyword, call.key), rules.refuse(postedText{textKeyword, call.text}))

	switch {
	case err != nil:
	case !slices.Contains(workflow.ReviewEventWords(), call.event):
		err = fmt.Errorf("pr_review: event is %q. Use one of: %s", call.event, strings.Join(workflow.ReviewEventWords(), ", "))
	case call.pr < 0:
		err = fmt.Errorf("pr_review: pr is %d. Give the number of a pull request, or leave pr out to review the pull request of the item", call.pr)
	}

	return call, err
}

// prEditKind is the step kind and the builtin name of pr_edit.
const prEditKind = "pr_edit"

// prEdit replaces the title and the body of the open pull request of the item. The forge reads each text before it writes, a text that is the same writes nothing, and a text that
// is not the one that expect_title or expect_body names is refused. changed says what this call wrote, so a replay after a crash between the write and the step record reads the new text and gives changed false.
// With failure "return" the cause is the field error and a line of the log, because the step itself is done.
func (s *script) prEdit(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := editArguments(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	return s.durable(prEditKind, call.label, func(ctx context.Context, name string) (stepResult, error) {
		edited, err := s.writes().Edit(ctx, s.in.Project, s.in.Item, call.req)
		if err != nil && call.failure == string(workflow.FailureReturn) {
			s.e.logger.WarnContext(ctx, "the edit of the pull request was refused or failed; the workflow goes on", "item", s.in.Item, "step", name, "error", err)

			return stepResult{Outputs: prEditOutputs(edited, s.e.redact(err.Error()))}, nil
		}

		return stepResult{Outputs: prEditOutputs(edited, "")}, s.partialEdit(edited, err)
	})
}

// oldTextLimit is the most characters of an old text that the error of a partial edit quotes. It is the width that the dry run gives to an error.
const oldTextLimit = dryOutLimit

// partialEdit adds the old text of a write that went through to the error of a write that failed after it, because a failed step records no result. A failure with no write gives the error as it is.
// The error quotes at most oldTextLimit characters of each old text and says when it cut the text.
func (s *script) partialEdit(edited EditResult, err error) error {
	if err == nil || !edited.Changed {
		return err
	}

	return fmt.Errorf("%w (an earlier write of this call went through: the old body was %q and the old title was %q)", err, s.quotedOld(edited.OldBody), s.quotedOld(edited.OldTitle))
}

// quotedOld is an old text after the redactor, cut to oldTextLimit characters and left as it is when it is shorter. The redactor reads the whole text, so a secret that the cut would split is still redacted.
func (s *script) quotedOld(text string) string {
	text = s.e.redact(text)

	if cut := model.FirstRunes(text, oldTextLimit); cut != text {
		return fmt.Sprintf("%s… (cut at %d characters)", cut, oldTextLimit)
	}

	return text
}

// editCall is a pr_edit call after its arguments passed the checks. failure is a mode of workflow.FailureModes.
type editCall struct {
	req            EditRequest
	label, failure string
}

// editArguments unpacks the arguments of a pr_edit call and refuses a call with no title and no body, an expected text with no new text, a text that matches forbid_text and an unknown failure mode.
func editArguments(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (editCall, error) {
	call := editCall{failure: string(workflow.FailureRaise)}

	rules, err := unpackPosting(b, args, kwargs, map[string]any{
		titleKeyword: &call.req.Title, bodyKeyword: &call.req.Body, expectTitleKeyword: &call.req.ExpectTitle, expectBodyKeyword: &call.req.ExpectBody, failureKeyword: &call.failure, nameKeyword: &call.label,
	})
	if err != nil {
		return editCall{}, err
	}

	return call, errors.Join(call.req.check(), rules.refuse(postedText{titleKeyword, call.req.Title}, postedText{bodyKeyword, call.req.Body}))
}

// check refuses a request that gives no text, and an expected text for a part that the request leaves alone.
func (r EditRequest) check() error {
	return workflow.EditText(r.Title != "", r.Body != "", r.ExpectTitle != "", r.ExpectBody != "")
}

// prThreadResolveKind is the step kind and the builtin name of pr_thread_resolve.
const prThreadResolveKind = "pr_thread_resolve"

// prThreadResolve resolves one review thread of the pull request of the item, or of the pull request pr. The thread is an id that pr_feedback gave.
// A thread that is resolved already writes nothing and gives changed false. A thread that is no thread of the pull request, and a forge that cannot resolve threads, are refusals.
// resolved is the state of the thread after the call. changed says what this call wrote, so a replay after a crash between the write and the step record reads the thread as resolved and gives changed false.
// With failure "return" the cause is the field error.
func (s *script) prThreadResolve(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := threadResolveArguments(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	return s.durable(prThreadResolveKind, call.label, func(ctx context.Context, _ string) (stepResult, error) {
		number, changed, err := s.writes().ResolveThread(ctx, s.in.Project, s.in.Item, call.pr, call.thread)
		if err != nil && call.failure == string(workflow.FailureReturn) {
			return stepResult{Outputs: prThreadResolveOutputs(0, false, false, s.e.redact(err.Error()))}, nil
		}

		return stepResult{Outputs: prThreadResolveOutputs(number, err == nil, changed, "")}, err
	})
}

// resolveCall is a pr_thread_resolve call after its arguments passed the checks. failure is a mode of workflow.FailureModes.
type resolveCall struct {
	thread, label, failure string
	pr                     int
}

// threadResolveArguments unpacks the arguments of a pr_thread_resolve call and refuses an empty thread, a pull request number below 0 and an unknown failure mode.
func threadResolveArguments(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (resolveCall, error) {
	call := resolveCall{failure: string(workflow.FailureRaise)}

	if err := unpack(b, args, kwargs, map[string]any{threadKeyword: &call.thread, prKeyword: &call.pr, failureKeyword: &call.failure, nameKeyword: &call.label}); err != nil {
		return resolveCall{}, err
	}

	err := workflow.NotEmpty(threadKeyword, call.thread)
	if err == nil && call.pr < 0 {
		err = fmt.Errorf("pr_thread_resolve: pr is %d. Give the number of a pull request, or leave pr out to resolve a thread of the pull request of the item", call.pr)
	}

	return call, err
}

// prOpen opens the draft pull request of the item once, sets its body and links it into the native stack of its parent. The forge finds an open pull request
// on the branch of the item first, so a resume after a lost record opens no second one. The body is written as given, and a pull request that is open is not written.
func (s *script) prOpen(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var req OpenRequest

	label, rules, err := unpackOpen(b, args, kwargs, &req)
	if err != nil {
		return nil, err
	}

	if err = errors.Join(req.check(), rules.refuse(postedText{titleKeyword, req.Title}, postedText{bodyKeyword, req.Body})); err != nil {
		return nil, err
	}

	return s.durable("pr_open", label, func(ctx context.Context, _ string) (stepResult, error) {
		opened, err := s.writes().Open(ctx, s.in.Project, s.in.Item, req)

		return stepResult{Outputs: openOutputs(opened)}, err
	})
}

// unpackOpen unpacks the arguments of a pr_open call into req. It returns the label of the call and the forbid_text patterns.
func unpackOpen(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple, req *OpenRequest) (label string, rules textRules, err error) {
	rules, err = unpackPosting(b, args, kwargs, map[string]any{
		titleKeyword: &req.Title, baseKeyword: &req.Base, bodyKeyword: &req.Body, parentKeyword: &req.Parent, nameKeyword: &label,
	})

	return label, rules, err
}

// check refuses a request with no title or no base.
func (r OpenRequest) check() error {
	return errors.Join(workflow.NotEmpty("title", r.Title), workflow.NotEmpty(baseKeyword, r.Base))
}

// issueEditKind is the step kind and the builtin name of issue_edit.
const issueEditKind = "issue_edit"

// The keywords of issue_edit that no other builtin takes.
const (
	numberKeyword    = "number"
	addKeyword       = "add"
	removeKeyword    = "remove"
	milestoneKeyword = "milestone"
	copyFromKeyword  = "copy_from"
)

// issueEdit adds and removes labels and sets the milestone of an issue or a pull request by its forge number, or of the open pull request of the item when number is left out.
// The forge reads the labels and the milestone before it writes and writes only the difference, so a repeat writes nothing. A label or a milestone that the repository lacks is refused, and no label is made.
// changed says what this call wrote, so a replay after a crash between the write and the step record reads the new state and gives changed false. With failure "return" the cause is the field error.
func (s *script) issueEdit(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := tagArguments(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	return s.durable(issueEditKind, call.label, func(ctx context.Context, _ string) (stepResult, error) {
		tagged, err := s.writes().Tag(ctx, s.in.Project, s.in.Item, call.req)
		if err != nil && call.failure == string(workflow.FailureReturn) {
			return stepResult{Outputs: issueEditOutputs(tagged, s.e.redact(err.Error()))}, nil
		}

		return stepResult{Outputs: issueEditOutputs(tagged, "")}, s.partialTag(tagged, err)
	})
}

// partialTag adds the labels that a write put on or took off to the error of a write that failed after it, because a failed step records no result. A failure with no write gives the error as it is.
func (s *script) partialTag(tagged TagResult, err error) error {
	if err == nil || !tagged.Changed {
		return err
	}

	return fmt.Errorf("%w (an earlier write of this call went through: %s)", err, s.e.redact(tagged.wrote()))
}

// wrote says which labels the call put on and took off.
func (r TagResult) wrote() string {
	var parts []string

	if len(r.Added) > 0 {
		parts = append(parts, "added "+quotedList(r.Added))
	}

	if len(r.Removed) > 0 {
		parts = append(parts, "removed "+quotedList(r.Removed))
	}

	return strings.Join(parts, ", ")
}

// quotedList writes each name between quotes, separated by commas.
func quotedList(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = fmt.Sprintf("%q", name)
	}

	return strings.Join(quoted, ", ")
}

// tagCall is an issue_edit call after its arguments passed the checks. failure is a mode of workflow.FailureModes.
// add and remove are the lists as the script gave them, until words reads them into req.
type tagCall struct {
	req            TagRequest
	add, remove    starlark.Value
	label, failure string
}

// tagArguments unpacks the arguments of an issue_edit call and refuses a call that changes nothing, an empty label name, a label in both add and remove, a number or a source below 0,
// a label name or a milestone title that matches forbid_text, and an unknown failure mode.
func tagArguments(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (tagCall, error) {
	call := tagCall{failure: string(workflow.FailureRaise)}

	rules, err := unpackPosting(b, args, kwargs, map[string]any{
		numberKeyword: &call.req.Number, addKeyword: &call.add, removeKeyword: &call.remove, milestoneKeyword: &call.req.Milestone,
		copyFromKeyword: &call.req.CopyFrom, failureKeyword: &call.failure, nameKeyword: &call.label,
	})
	if err != nil {
		return tagCall{}, err
	}

	if err = call.words(); err != nil {
		return tagCall{}, err
	}

	return call, errors.Join(call.req.check(), rules.refuse(call.req.posted()...))
}

// words reads the add and remove lists of the call into the request.
func (c *tagCall) words() (err error) {
	if c.req.Add, err = workflow.Words(addKeyword, c.add); err != nil {
		return err
	}

	c.req.Remove, err = workflow.Words(removeKeyword, c.remove)

	return err
}

// check refuses a request that changes nothing, a number or a source below 0, an empty label name, and a label that is in both lists.
func (r TagRequest) check() error {
	if err := workflow.TagKeywords(len(r.Add) > 0, len(r.Remove) > 0, r.Milestone != "", r.CopyFrom != 0); err != nil {
		return err
	}

	return errors.Join(r.checkNumbers(), r.checkNames())
}

// checkNumbers refuses a number or a source below 0.
func (r TagRequest) checkNumbers() error {
	switch {
	case r.Number < 0:
		return fmt.Errorf("issue_edit: number is %d. Give the number of an issue or a pull request, or leave number out to change the pull request of the item", r.Number)
	case r.CopyFrom < 0:
		return fmt.Errorf("issue_edit: copy_from is %d. Give the number of an issue or a pull request, or leave copy_from out", r.CopyFrom)
	}

	return nil
}

// checkNames refuses an empty label name, and a label that is in add and in remove. The compare ignores case, as the forges do.
func (r TagRequest) checkNames() error {
	if err := errors.Join(emptyLabel(addKeyword, r.Add), emptyLabel(removeKeyword, r.Remove)); err != nil {
		return err
	}

	for _, name := range r.Add {
		if slices.ContainsFunc(r.Remove, func(other string) bool { return strings.EqualFold(name, other) }) {
			return fmt.Errorf("issue_edit: label %q is in add and in remove", name)
		}
	}

	return nil
}

// emptyLabel refuses a list that holds an empty label name.
func emptyLabel(keyword string, names []string) error {
	if slices.Contains(names, "") {
		return fmt.Errorf("issue_edit: %s holds an empty label", keyword)
	}

	return nil
}

// posted lists the text that the call writes: the milestone title, and each label to add. A label to remove writes no text.
func (r TagRequest) posted() []postedText {
	posted := make([]postedText, 0, len(r.Add)+1)

	if r.Milestone != "" {
		posted = append(posted, postedText{milestoneKeyword, r.Milestone})
	}

	for _, name := range r.Add {
		posted = append(posted, postedText{addKeyword, name})
	}

	return posted
}
