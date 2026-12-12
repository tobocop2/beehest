package flow

import (
	"slices"

	"github.com/tobocop2/beehest/internal/model"
)

// The state of the CI of a pull request head, as the result of pr_checks gives it.
const (
	checksSuccess = "success"
	checksFailure = "failure"
	checksPending = "pending"
)

// checkRow is one check in the result of pr_checks. State is the bucket. Conclusion is the raw text that the forge gives for the outcome.
// Engine is true for a status that the engine posts itself. Name, Workflow, Conclusion and Link are empty on a check of a foreign pull request of a run that may not hold foreign text.
type checkRow struct {
	Name       string `json:"name"`
	Workflow   string `json:"workflow"`
	State      string `json:"state"`
	Conclusion string `json:"conclusion"`
	Link       string `json:"link"`
	Engine     bool   `json:"engine"`
}

// checksFold is the result of pr_checks: the state of the head, the counts of the checks that count, the required names that no check has, and every check.
type checksFold struct {
	State                                   string
	Total, Passed, Failed, Pending, Skipped int
	Missing                                 []string
	Rows                                    []checkRow
}

// foldChecks folds the checks of a pull request head to one state. A status that the engine posts counts for nothing: it is listed with Engine true.
// A moved head is pending. Else a failed or canceled check is a failure, and it outranks a pending one. Else a pending check, a required name that no counted check has,
// or no counted check at all is pending. Else the state is success, so a head with only skipped checks is a success with Passed 0.
// When withhold is true, the text of every row is empty.
func foldChecks(pull PullChecks, require []string, withhold bool) checksFold {
	fold := checksFold{Rows: make([]checkRow, len(pull.Rows))}
	counted := make([]model.Check, 0, len(pull.Rows))

	for i, check := range pull.Rows {
		fold.Rows[i] = checkRowOf(check, withhold, pull.postedByEngine(check))

		if !fold.Rows[i].Engine {
			counted = append(counted, check)
		}
	}

	tally := model.TallyChecks(counted, require)
	fold.Total, fold.Passed, fold.Failed, fold.Pending, fold.Skipped = tally.Total(), tally.Passed, len(tally.Failed), len(tally.Pending), len(tally.Skipped)
	fold.Missing = tally.Missing
	fold.State = fold.stateOf(pull.Moved)

	return fold
}

// postedByEngine says whether the row is a status of the engine. The decision is per row. The name must be an engine name, and the row must be a bare status:
// a check run names a workflow or a link, and the engine posts statuses with neither, so a check run is never the engine's own whatever its name.
// Then the row is the engine's own when the forge did not tell a poster, or when the poster of the name is the account of the engine.
// A row with an engine name from any other poster counts like any check.
func (p PullChecks) postedByEngine(check model.Check) bool {
	if check.Workflow != "" || check.Link != "" || !slices.Contains(model.RequiredContexts(), check.Name) {
		return false
	}

	return !p.PosterKnown || slices.Contains(p.Posted, check.Name)
}

// checkRowOf is the row of one check. Engine is true for a status that the engine posts.
func checkRowOf(check model.Check, withhold, engine bool) checkRow {
	return checkRow{
		Name: unlessWithheld(check.Name, withhold), Workflow: unlessWithheld(check.Workflow, withhold), State: string(check.Bucket),
		Conclusion: unlessWithheld(check.State, withhold), Link: unlessWithheld(check.Link, withhold), Engine: engine,
	}
}

// stateOf judges the totals: a moved head is pending, then a failure, then pending, then success.
func (f *checksFold) stateOf(moved bool) string {
	switch {
	case moved:
		return checksPending
	case f.Failed > 0:
		return checksFailure
	case f.Pending > 0 || len(f.Missing) > 0 || f.Total == 0:
		return checksPending
	}

	return checksSuccess
}
