package forge

import (
	"context"
	"errors"

	"github.com/tobocop2/beehest/internal/model"
)

// Ability is one optional thing that a forge can do. A forge has an ability when it implements the interface of the ability.
// The string is the name that a refusal prints.
type Ability string

// The abilities. The core methods of Forge are not in the list: every forge has them.
const (
	AbilityStatuses    Ability = "commit statuses"
	AbilityOpener      Ability = "opening pull requests"
	AbilityStacks      Ability = "native stacks"
	AbilitySyncer      Ability = "syncing a branch"
	AbilityAssignees   Ability = "issue assignees"
	AbilityAssociation Ability = "the association of an author"
	AbilityReadyMarks  Ability = "ready marks"
	AbilityQueue       Ability = "queued merges"
	AbilityAncestry    Ability = "commit ancestry"
	AbilityTrees       Ability = "commit trees"
	AbilityLogs        Ability = "check logs"
	AbilityAlerts      Ability = "security alerts"
	AbilityReviews     Ability = "posting reviews"
	AbilityMerged      Ability = "merged pull requests"

	AbilityThreadResolve Ability = "resolving review threads"
	AbilityTags          Ability = "labels and milestones"
	AbilityRuns          Ability = "workflow runs"
	AbilityHolders       Ability = "setting the reviews of strangers aside"
)

// Abilities returns every ability, in the order of the list above.
func Abilities() []Ability {
	return []Ability{
		AbilityStatuses, AbilityOpener, AbilityStacks, AbilitySyncer, AbilityAssignees, AbilityAssociation, AbilityReadyMarks,
		AbilityQueue, AbilityAncestry, AbilityTrees, AbilityLogs, AbilityAlerts, AbilityReviews, AbilityMerged, AbilityThreadResolve, AbilityTags, AbilityRuns, AbilityHolders,
	}
}

// ErrNoCapability is the cause when a forge cannot do what a caller asks. A caller tests for it with errors.Is.
// It is the value that the merge tests for, which lives in the model.
var ErrNoCapability = model.ErrNoCapability

// NoCapability returns an error with the cause ErrNoCapability. It names the ability and the reason.
func NoCapability(a Ability, reason string) error {
	return &model.MissingAbility{Ability: string(a), Reason: reason}
}

// Queuer is the optional side of a forge that queues a merge. A forge that lacks it cannot merge a pull request in a native stack.
// AutoMergePR returns when the forge has accepted the queued merge, not when it has merged.
// The forge checks the pin (the expected head) when it enables the queued merge, not when it merges, and a push by a user with write access keeps it armed.
// DisableAutoMergePR turns the queued merge off, and it succeeds when none is armed.
type Queuer interface {
	AutoMergePR(ctx context.Context, pr int, sha string) error
	DisableAutoMergePR(ctx context.Context, pr int) error
}

// Ancestry is the optional side of a forge that compares commits. Compare reads the status and both counts of the comparison of commit with the base,
// and Comparison.Contains is true when commit is the base tip or lies in its history.
type Ancestry interface {
	Compare(ctx context.Context, commit, base string) (model.Comparison, error)
}

// Trees is the optional side of a forge that reads trees. CommitTree returns the tree id of a commit.
// TreeBlobs returns the files of a tree, path to mode and content id; a list cut short is an error.
type Trees interface {
	CommitTree(ctx context.Context, commit string) (string, error)
	TreeBlobs(ctx context.Context, tree string) (map[string]string, error)
}

// Logs is the optional side of a forge that reads the log of a check. FailedLog returns the log of the failed steps of the check run at link.
type Logs interface {
	FailedLog(ctx context.Context, link string) (string, error)
}

// Runs is the optional side of a forge that lists, cancels and reruns the workflow runs of its CI.
// WorkflowRuns lists the runs that a push or a pull request of the branch of this repository started: each run that has not ended, and with a tip also each run at that commit.
// BranchTip is the commit at the tip of a branch. CancelRun asks the forge to stop one run, and RerunRun starts one run again.
// ActiveWorkflows counts the workflows of the repository that are not disabled.
type Runs interface {
	WorkflowRuns(ctx context.Context, branch, tip string) ([]model.WorkflowRun, error)
	BranchTip(ctx context.Context, branch string) (string, error)
	CancelRun(ctx context.Context, id int64) error
	RerunRun(ctx context.Context, id int64) error
	ActiveWorkflows(ctx context.Context) (int, error)
}

// HolderReads is the optional side of a forge that knows how each reviewer stands to the repository, so that its reads can set the reviews and the threads of strangers aside.
// MergeHolders returns the setting that OpenChangeRequests, ReviewThreads, UnresolvedThreads, Reviews and OwnPulls apply. It needs no call to the forge.
type HolderReads interface {
	MergeHolders() model.MergeHolders
}

// Prober is the optional side of a forge whose ability depends on the instance, such as a plan tier or a feature that the owner switched off.
// Probe returns nil when the ability works, and an error with the cause ErrNoCapability when it does not. Any other error is a failed read.
// A caller calls Probe only for an ability that Has reports.
type Prober interface {
	Probe(ctx context.Context, a Ability) error
}

// implements tells whether f implements the interface T.
func implements[T any](f any) bool {
	_, ok := f.(T)

	return ok
}

// holders gives, for each ability, the test of the interface that the ability names.
func holders() map[Ability]func(any) bool {
	return map[Ability]func(any) bool{
		AbilityStatuses:      implements[Statuses],
		AbilityOpener:        implements[Opener],
		AbilityStacks:        implements[Stacker],
		AbilitySyncer:        implements[Syncer],
		AbilityAssignees:     implements[AssigneeReads],
		AbilityAssociation:   implements[AssociationReads],
		AbilityReadyMarks:    implements[ReadyReads],
		AbilityQueue:         implements[Queuer],
		AbilityAncestry:      implements[Ancestry],
		AbilityTrees:         implements[Trees],
		AbilityLogs:          implements[Logs],
		AbilityAlerts:        implements[AlertReads],
		AbilityReviews:       implements[Reviewer],
		AbilityMerged:        implements[MergedPullsRead],
		AbilityThreadResolve: implements[ThreadResolver],
		AbilityTags:          implements[Tagger],
		AbilityRuns:          implements[Runs],
		AbilityHolders:       implements[HolderReads],
	}
}

// Has reports whether the forge implements the interface of the ability. It makes no call to the forge.
func Has(f any, a Ability) bool {
	held, known := holders()[a]

	return known && held(f)
}

// lacks returns the reason that the forge cannot do the ability, or nil. A forge that has the ability is asked by its Probe, when it has one.
func lacks(ctx context.Context, f any, need Ability) error {
	if !Has(f, need) {
		return NoCapability(need, "this forge does not have it")
	}

	if prober, probes := f.(Prober); probes {
		return prober.Probe(ctx, need)
	}

	return nil
}

// Need checks that the forge has each ability and that its Probe, when it has one, accepts each. The error joins one ErrNoCapability for each ability that is missing.
// A Probe that fails with another error returns that error.
func Need(ctx context.Context, f any, needs ...Ability) error {
	var missing []error

	for _, need := range needs {
		missing = append(missing, lacks(ctx, f, need))
	}

	return errors.Join(missing...)
}
