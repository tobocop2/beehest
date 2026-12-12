package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// Tag adds and removes labels and sets the milestone of an issue or a pull request of the project, or of the open pull request of the item when the number is 0.
// The check of the ability comes first, before any read. It reads the labels and the milestone of the target, and of the source of copy_from, and plans only the difference.
// It asks the forge to confirm that every label to add and the milestone exist before the first write, so a name that the repository lacks writes nothing.
// It then writes the labels to add, the labels to remove and the milestone, each only when the plan has it. A repeat reads the new state and plans nothing.
// When a write fails after another write went through, the result still shows the write that went through, next to the error.
func (p pulls) Tag(ctx context.Context, project, item string, req flow.TagRequest) (flow.TagResult, error) {
	built, err := p.forgeOf(project)
	if err != nil {
		return flow.TagResult{}, err
	}

	tagger, err := sideOf[forge.Tagger](ctx, built.Forge, forge.AbilityTags)
	if err != nil {
		return flow.TagResult{}, err
	}

	number := req.Number
	if number == 0 {
		if number, err = openPull(ctx, built, item); err != nil {
			return flow.TagResult{}, err
		}
	}

	return tagIssue(ctx, tagger, number, req)
}

// tagIssue plans the call for the issue or pull request number, checks that the names exist, and writes the plan.
func tagIssue(ctx context.Context, tagger forge.Tagger, number int, req flow.TagRequest) (flow.TagResult, error) {
	plan, err := planFrom(ctx, tagger, number, req)
	if err != nil {
		return flow.TagResult{}, err
	}

	if err = tagger.Require(ctx, plan.add, plan.milestone); err != nil {
		return flow.TagResult{}, err
	}

	done, err := plan.apply(ctx, tagger, number)
	if err != nil && !done.Changed {
		return flow.TagResult{}, err
	}

	return done, err
}

// planFrom reads the target, and the source of copy_from when the call has one, and plans the writes.
func planFrom(ctx context.Context, tagger forge.Tagger, number int, req flow.TagRequest) (tagPlan, error) {
	target, err := tagger.Tags(ctx, number)
	if err != nil {
		return tagPlan{}, fmt.Errorf("read the labels and the milestone of #%d: %w", number, err)
	}

	var source model.Tags

	if req.CopyFrom != 0 {
		if source, err = tagger.Tags(ctx, req.CopyFrom); err != nil {
			return tagPlan{}, fmt.Errorf("read the labels and the milestone of copy_from #%d: %w", req.CopyFrom, err)
		}
	}

	return newTagPlan(target, source, req), nil
}

// tagPlan is the difference between the target and the call. before is the state that the plan was made from.
type tagPlan struct {
	before          model.Tags
	add, remove     []string
	milestone       string
	milestoneBefore string
}

// newTagPlan makes the plan. A label is on the target or not without regard to case. The source adds its labels and gives its milestone unless the call names one, and it removes nothing.
// A label that the call removes is off the target after the call, also when the source has it.
func newTagPlan(target, source model.Tags, req flow.TagRequest) tagPlan {
	wanted := append(slices.Clone(req.Add), source.Labels...)
	wanted = slices.DeleteFunc(wanted, func(name string) bool { return containsFold(req.Remove, name) })

	milestone := req.Milestone
	if milestone == "" {
		milestone = source.Milestone
	}

	if milestone == target.Milestone {
		milestone = ""
	}

	return tagPlan{
		before: target, add: missingFrom(wanted, target.Labels), remove: presentIn(req.Remove, target.Labels), milestone: milestone, milestoneBefore: target.Milestone,
	}
}

// missingFrom returns the names that the held list lacks, once each, in order. The compare ignores case.
func missingFrom(names, held []string) []string {
	var missing []string

	for _, name := range names {
		if !containsFold(held, name) && !containsFold(missing, name) {
			missing = append(missing, name)
		}
	}

	return missing
}

// presentIn returns the held names that the names ask for, in the spelling of the held list. The compare ignores case.
func presentIn(names, held []string) []string {
	var present []string

	for _, name := range held {
		if containsFold(names, name) {
			present = append(present, name)
		}
	}

	return present
}

// containsFold reports whether the list holds the name, without regard to case.
func containsFold(list []string, name string) bool {
	return slices.ContainsFunc(list, func(other string) bool { return strings.EqualFold(name, other) })
}

// apply writes the plan: the labels to add, the labels to remove and the milestone. The result shows each write that went through, also when a later write fails.
func (t tagPlan) apply(ctx context.Context, tagger forge.Tagger, number int) (flow.TagResult, error) {
	done := flow.TagResult{Number: number, Labels: slices.Clone(t.before.Labels), Milestone: t.before.Milestone}

	if err := t.writeLabels(ctx, tagger, number, &done); err != nil {
		return done, err
	}

	if t.milestone == "" {
		return done, nil
	}

	if err := tagger.SetMilestone(ctx, number, t.milestone); err != nil {
		return done, err
	}

	done.Changed, done.OldMilestone, done.Milestone = true, t.milestoneBefore, t.milestone

	return done, nil
}

// writeLabels writes the labels to add, then the labels to remove, and records each write in done.
func (t tagPlan) writeLabels(ctx context.Context, tagger forge.Tagger, number int, done *flow.TagResult) error {
	if len(t.add) > 0 {
		if err := tagger.AddLabels(ctx, number, t.add); err != nil {
			return err
		}

		done.Changed, done.Added = true, t.add
		done.Labels = append(done.Labels, t.add...)
	}

	if len(t.remove) > 0 {
		if err := tagger.RemoveLabels(ctx, number, t.remove); err != nil {
			return err
		}

		done.Changed, done.Removed = true, t.remove
		done.Labels = slices.DeleteFunc(done.Labels, func(name string) bool { return containsFold(t.remove, name) })
	}

	return nil
}
