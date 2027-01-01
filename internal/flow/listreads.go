package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// The step kinds and the builtin names of the three reads of the open work. The library queue.star builds the queue from them.
const (
	itemListKind = "item_list"
	prListKind   = "pr_list"
	runReadKind  = "run_read"

	// prMergedKind is the builtin that lists the pull requests merged into a base with the issues that each one closes.
	prMergedKind = "pr_merged"
)

// holdStep is the name of the step that reads the hold of an item at the start of a run that spawn started.
const holdStep = kindHold + ":start"

// heldCode is the exit code of a stop for a held item. It is the code that claim_stop gives for the hold label.
const heldCode = 9

var (
	errNoItemList = &absentError{message: "this build cannot read the open items. Use a build that sets a queue reader", step: "read the open items of the project"}
	errNoPullList = &absentError{message: "this build cannot read the open pull requests. Use a build that sets a queue reader", step: "read the open pull requests of the project"}
	errNoMerged   = &absentError{message: "this build cannot read the merged pull requests. Use a build that sets a queue reader", step: "read the merged pull requests"}
)

// queueReader reads the open work of a project: the open items of its tracker and the open pull requests of its forge.
// ItemList reads the items that carry the label, or every open item when label is empty. OpenPulls reads the open pull requests on the base, or every one when base is empty.
type queueReader interface {
	ItemList(ctx context.Context, project, label string) ([]model.Item, error)
	OpenPulls(ctx context.Context, project, base string) ([]model.OpenPull, error)
	// PullState reads the state of one pull request, open or not: OPEN, CLOSED or MERGED.
	PullState(ctx context.Context, project string, pr int) (string, error)
	// IssueState reads the state of one issue: OPEN or CLOSED. A forge that cannot answer is an error, never a state.
	// found is false, with no state and no error, for a project whose tracker has no issue numbers.
	IssueState(ctx context.Context, project string, number int) (state string, found bool, err error)
	// PullClosing reads the issues that merging the pull request with the number closes, as ClosingIssues of the forge of a run lists them. A pull request that is gone is an error.
	PullClosing(ctx context.Context, project string, pr int) ([]model.IssueRef, error)
	// MergedPulls reads the pull requests merged into the base. A project that cannot list them gives none. A failed read is an error.
	MergedPulls(ctx context.Context, project, base string) ([]model.MergedPull, error)
}

// listDefs lists the builtins that read the open work of the project.
func listDefs() []builtinDef {
	return []builtinDef{
		{name: itemListKind, call: (*script).itemList},
		{name: prListKind, call: (*script).prList},
		{name: prMergedKind, call: (*script).prMerged},
		{name: runReadKind, call: (*script).runRead},
	}
}

// listedItem is one open item of the result of item_list. Labels is an empty list, never null.
type listedItem struct {
	ID       string   `json:"id"`
	Severity string   `json:"severity"`
	Hold     bool     `json:"hold"`
	Parent   string   `json:"parent"`
	Assignee string   `json:"assignee"`
	HeldBy   string   `json:"held_by"`
	Title    string   `json:"title"`
	Labels   []string `json:"labels"`
	Foreign  bool     `json:"foreign"`
}

// listedPull is one open pull request of the result of pr_list. Labels is an empty list, never null.
type listedPull struct {
	Number         int      `json:"number"`
	Branch         string   `json:"branch"`
	Base           string   `json:"base"`
	Author         string   `json:"author"`
	Draft          bool     `json:"draft"`
	Title          string   `json:"title"`
	Labels         []string `json:"labels"`
	ReviewDecision string   `json:"review_decision"`
	Foreign        bool     `json:"foreign"`
	// CrossRepository is true when the head branch is in another repository.
	CrossRepository bool `json:"cross_repository"`
}

// listedRun is the last run of one item in the result of run_read. Value is the JSON value of a done run, and null for any other.
// StopCode is the exit code of the stop of a stopped run, and 0 for any other.
// Waiting is true for a running item that waits for a person, and GavePlace for one that gave its place in the items queue back.
type listedRun struct {
	Item       string          `json:"item"`
	State      string          `json:"state"`
	Value      json.RawMessage `json:"value"`
	StopStep   string          `json:"stop_step"`
	StopReason string          `json:"stop_reason"`
	StopCode   int             `json:"stop_code"`
	Waiting    bool            `json:"waiting"`
	GavePlace  bool            `json:"gave_place"`
}

// listedMerged is one pull request of the result of pr_merged. Closing is an empty list, never null.
type listedMerged struct {
	Number  int              `json:"number"`
	Base    string           `json:"base"`
	Closing []model.IssueRef `json:"closing"`
}

// itemListOutputs are the fields of item_list: the open items, in the order of the tracker. A foreign item has no title when withhold is true.
func itemListOutputs(items []model.Item, withhold bool) map[string]any {
	listed := make([]listedItem, len(items))

	for i, item := range items {
		foreign := item.Foreign()
		listed[i] = listedItem{
			ID: item.ID, Severity: string(item.Severity), Hold: item.Hold, Parent: item.Parent, Assignee: item.Assignee, HeldBy: item.HeldBy,
			Title: unlessWithheld(item.Title, foreign && withhold), Labels: append([]string{}, item.Labels...), Foreign: foreign,
		}
	}

	return map[string]any{workflow.ItemsKeyword: listed}
}

// prListOutputs are the fields of pr_list: the open pull requests, in the order of the forge. A foreign pull request has no title when withhold is true.
func prListOutputs(pulls []model.OpenPull, withhold bool) map[string]any {
	listed := make([]listedPull, len(pulls))

	for i, pull := range pulls {
		foreign := pull.Foreign()
		listed[i] = listedPull{
			Number: pull.Number, Branch: pull.Branch, Base: pull.Base, Author: pull.Author, Draft: pull.Draft, Title: unlessWithheld(pull.Title, foreign && withhold),
			Labels: append([]string{}, pull.Labels...), ReviewDecision: pull.ReviewDecision, Foreign: foreign,
			CrossRepository: pull.CrossRepository != nil && *pull.CrossRepository,
		}
	}

	return map[string]any{pullsField: listed}
}

// prMergedOutputs are the fields of pr_merged: the pull requests merged into the base, in the order of the forge, each with the issues that it closes.
func prMergedOutputs(pulls []model.MergedPull) map[string]any {
	listed := make([]listedMerged, len(pulls))

	for i, pull := range pulls {
		listed[i] = listedMerged{Number: pull.Number, Base: pull.Base, Closing: append([]model.IssueRef{}, pull.Closing...)}
	}

	return map[string]any{pullsField: listed}
}

// unlessWithheld is the text, or the empty string when the text is withheld.
func unlessWithheld(text string, withheld bool) string {
	if withheld {
		return ""
	}

	return text
}

// runReadOutputs are the fields of run_read: the last run of each item, in the order asked, and the free slots of the items queue.
func runReadOutputs(views []runView, free int) map[string]any {
	runs := make([]listedRun, len(views))

	for i, view := range views {
		runs[i] = listedRun{Item: view.Item, State: view.State, Value: view.Value, StopStep: view.StopStep, StopReason: view.StopReason, StopCode: view.StopCode, Waiting: view.Waiting, GavePlace: view.GavePlace}
	}

	return map[string]any{runsField: runs, "free": free}
}

// itemList reads the open items of the project that carry the label, or every open item when label is empty, in one recorded step.
// A replay returns the first answer. A read that fails ends the step.
func (s *script) itemList(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var label, name string

	if err := unpack(b, args, kwargs, map[string]any{"label": &label, nameKeyword: &name}); err != nil {
		return nil, err
	}

	if s.e.deps.Queue == nil {
		return nil, errNoItemList
	}

	return s.durable(itemListKind, name, func(ctx context.Context, _ string) (stepResult, error) {
		items, err := s.e.itemsOf(ctx, s.in.Project, label)
		foreign := slices.ContainsFunc(items, func(i model.Item) bool { return i.Foreign() })

		return stepResult{Outputs: itemListOutputs(items, s.e.withholdForeign(ctx, s.in, foreign))}, err
	})
}

// prList reads the open pull requests of the project on the base, or every open pull request when base is empty, in one recorded step.
func (s *script) prList(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var base, name string

	if err := unpack(b, args, kwargs, map[string]any{baseKeyword: &base, nameKeyword: &name}); err != nil {
		return nil, err
	}

	if s.e.deps.Queue == nil {
		return nil, errNoPullList
	}

	return s.durable(prListKind, name, func(ctx context.Context, _ string) (stepResult, error) {
		pulls, err := s.e.pullsOf(ctx, s.in.Project, base)
		foreign := slices.ContainsFunc(pulls, func(p model.OpenPull) bool { return p.Foreign() })

		return stepResult{Outputs: prListOutputs(pulls, s.e.withholdForeign(ctx, s.in, foreign))}, err
	})
}

// prMerged reads the newest pull requests merged into the base, each with the issues that it closes by keyword, in one recorded step.
// A replay returns the first answer. A read that fails ends the step.
func (s *script) prMerged(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var base, name string

	if err := unpack(b, args, kwargs, map[string]any{baseKeyword: &base, nameKeyword: &name}); err != nil {
		return nil, err
	}

	if s.e.deps.Queue == nil {
		return nil, errNoMerged
	}

	return s.durable(prMergedKind, name, func(ctx context.Context, _ string) (stepResult, error) {
		pulls, err := s.e.mergedOf(ctx, s.in.Project, base)

		return stepResult{Outputs: prMergedOutputs(pulls)}, err
	})
}

// runRead reads the free slots of the items queue, then the last run of each item, in one recorded step. The slots come first, so a slot that a run left a moment ago does not show as taken.
func (s *script) runRead(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var (
		listed starlark.Value
		name   string
	)

	if err := unpack(b, args, kwargs, map[string]any{workflow.ItemsKeyword: &listed, nameKeyword: &name}); err != nil {
		return nil, err
	}

	items, err := workflow.Words(workflow.ItemsKeyword, listed)
	if err != nil {
		return nil, err
	}

	return s.durable(runReadKind, name, func(context.Context, string) (stepResult, error) {
		views, free, err := s.e.lastRuns(items, workflowID(s.ctx))

		return stepResult{Outputs: runReadOutputs(views, free)}, err
	})
}

// holdAtStart stops a run that spawn started when its item is on hold in the tracker now. The tracker can change between the queue read and the start of the run.
// The read is a recorded step, so a replay takes the same branch. A build with no queue reader checks nothing.
func (s *script) holdAtStart() error {
	if s.in.Entry == "" || s.e.deps.Queue == nil {
		return nil
	}

	held, err := runStep(s.e, s.ctx, holdStep, func(c context.Context) (bool, error) {
		items, err := s.e.deps.Queue.ItemList(c, s.in.Project, "")

		return slices.ContainsFunc(items, func(i model.Item) bool { return i.ID == s.in.Item && i.Hold }), err
	})
	if err != nil {
		return fmt.Errorf("read the hold of item %s: %w", s.in.Item, err)
	}

	if held {
		s.stopped = &Stopped{Step: "queue", RC: heldCode, Output: "item " + s.in.Item + " is on hold"}

		return errStopped
	}

	return nil
}
