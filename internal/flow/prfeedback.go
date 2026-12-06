package flow

import (
	"context"
	"fmt"
	"slices"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// The step kind and the keywords of pr_feedback, and the result fields that only it has.
const (
	prFeedbackKind  = "pr_feedback"
	authorsKeyword  = "authors"
	botsKeyword     = "bots"
	stateKeyword    = "state"
	threadsField    = "threads"
	reviewsField    = "reviews"
	omittedField    = "omitted"
	unresolvedField = "unresolved"
)

// The values of the state keyword of pr_feedback.
const (
	threadsUnresolved = "unresolved"
	threadsResolved   = "resolved"
	threadsAll        = "all"
)

// feedbackRow is one comment of a thread in the result of pr_feedback. Text is empty on a foreign comment of a run that may not hold foreign text.
type feedbackRow struct {
	Author    string `json:"author"`
	Bot       bool   `json:"bot"`
	Foreign   bool   `json:"foreign"`
	Text      string `json:"text"`
	URL       string `json:"url"`
	CreatedAt string `json:"created_at"`
}

// feedbackThread is one review thread in the result of pr_feedback. Author, Bot, Foreign and URL are those of the first comment.
// Path is empty and Line is 0 for a thread that the forge gives no place, such as an outdated one.
type feedbackThread struct {
	ID       string        `json:"id"`
	Resolved bool          `json:"resolved"`
	Path     string        `json:"path"`
	Line     int           `json:"line"`
	URL      string        `json:"url"`
	Author   string        `json:"author"`
	Bot      bool          `json:"bot"`
	Foreign  bool          `json:"foreign"`
	More     bool          `json:"more"`
	Comments []feedbackRow `json:"comments"`
}

// feedbackReview is one review in the result of pr_feedback. Text is empty on a foreign review of a run that may not hold foreign text.
type feedbackReview struct {
	Author      string `json:"author"`
	Bot         bool   `json:"bot"`
	Foreign     bool   `json:"foreign"`
	State       string `json:"state"`
	Commit      string `json:"commit"`
	Text        string `json:"text"`
	SubmittedAt string `json:"submitted_at"`
}

// feedbackFilter is the rule of a pr_feedback call for the threads it lists. Authors are logins as LoginKey writes them.
type feedbackFilter struct {
	authors []string
	bots    bool
	state   string
}

// keeps reports whether the thread passes the rule: its state matches, and its first comment passes the author rule.
func (f feedbackFilter) keeps(thread model.Thread) bool {
	return f.stateKeeps(thread.Resolved) && f.authorKeeps(thread)
}

// stateKeeps reports whether a thread with the state passes the state keyword.
func (f feedbackFilter) stateKeeps(resolved bool) bool {
	switch f.state {
	case threadsResolved:
		return resolved
	case threadsAll:
		return true
	}

	return !resolved
}

// authorKeeps reports whether the author of the first comment passes: a listed login always stays, and with a list no other login stays. A bot that is not listed needs bots true.
func (f feedbackFilter) authorKeeps(thread model.Thread) bool {
	var first model.ThreadNote
	if len(thread.Comments) > 0 {
		first = thread.Comments[0]
	}

	listed := slices.Contains(f.authors, model.LoginKey(first.Author))

	return listed || (len(f.authors) == 0 && (!first.Bot || f.bots))
}

// feedbackCall is a pr_feedback call after its arguments passed the checks.
type feedbackCall struct {
	filter feedbackFilter
	label  string
	pr     int
}

// feedbackArguments unpacks the keywords of a pr_feedback call. A call with no state keeps the unresolved threads, and a call with no bots keeps the bots.
func feedbackArguments(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (feedbackCall, error) {
	call := feedbackCall{filter: feedbackFilter{bots: true, state: threadsUnresolved}}

	var authors starlark.Value

	if err := unpack(b, args, kwargs, map[string]any{prKeyword: &call.pr, authorsKeyword: &authors, botsKeyword: &call.filter.bots, stateKeyword: &call.filter.state, nameKeyword: &call.label}); err != nil {
		return feedbackCall{}, err
	}

	if err := call.settle(authors); err != nil {
		return feedbackCall{}, err
	}

	return call, nil
}

// settle reads the logins of the call into the filter by their keys, and refuses a negative pull request number.
func (c *feedbackCall) settle(authors starlark.Value) error {
	logins, err := workflow.Words(authorsKeyword, authors)
	if err != nil {
		return err
	}

	for _, login := range logins {
		c.filter.authors = append(c.filter.authors, model.LoginKey(login))
	}

	if c.pr < 0 {
		return fmt.Errorf("pr_feedback: pr is %d. Give the number of a pull request, or leave pr out to read the pull request of the item", c.pr)
	}

	return nil
}

// prFeedback reads the review threads of the pull request of the item, or of the pull request pr, with every comment, and the reviews. The call keeps the threads that its keywords select.
// An item with no pull request gives found false and empty lists. The read is a recorded step, so a replay returns the first answer, and a failed read ends the run.
func (s *script) prFeedback(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := feedbackArguments(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	return s.durable(prFeedbackKind, call.label, func(ctx context.Context, _ string) (stepResult, error) {
		got, err := s.e.deps.Forge.Feedback(ctx, s.in.Project, s.in.Item, call.pr)
		if err != nil {
			return stepResult{}, fmt.Errorf("read the review of the pull request of item %s: %w", s.in.Item, err)
		}

		return stepResult{Outputs: prFeedbackOutputs(got, call.filter, s.e.withholdForeign(ctx, s.in, got.foreign()))}, nil
	})
}

// foreign reports whether any comment or review that the feedback holds comes from another account than the owner.
func (f PullFeedback) foreign() bool {
	return slices.ContainsFunc(f.Threads, func(thread model.Thread) bool {
		return slices.ContainsFunc(thread.Comments, func(note model.ThreadNote) bool { return note.Association.Foreign() })
	}) || slices.ContainsFunc(f.Reviews, func(review model.Review) bool { return review.AuthorAssociation.Foreign() })
}
