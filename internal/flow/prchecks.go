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

// checksFold is the result of pr_checks: the state of the head, the counts of the checks that count, the required names that no check satisfies, and every check.
type checksFold struct {
	State                                   string
	Total, Passed, Failed, Pending, Skipped int
	Missing                                 []string
	Rows                                    []checkRow
}

// foldChecks folds the checks of a pull request head to one state. A status that the engine posts counts for nothing: it is listed with Engine true.
// The state is success only for a head that did not move and that the tally judges as passed. A head with only skipped checks is pending, unless the project accepts it.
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
	fold.State = pull.stateOf(tally.Verdict())

	return fold
}

// postedByEngine says whether the row is a status of the engine. The decision is per row. The row must be a bare status with an engine name.
// Then it is the engine's own when the forge did not tell a poster, or when the poster of the name is the account of the engine.
// A row with an engine name from any other poster counts like any check.
func (p PullChecks) postedByEngine(check model.Check) bool {
	return check.HasEngineName() && (!p.PosterKnown || slices.Contains(p.Posted, check.Name))
}

// checkRowOf is the row of one check. Engine is true for a status that the engine posts.
func checkRowOf(check model.Check, withhold, engine bool) checkRow {
	return checkRow{
		Name: unlessWithheld(check.Name, withhold), Workflow: unlessWithheld(check.Workflow, withhold), State: string(check.Bucket),
		Conclusion: unlessWithheld(check.State, withhold), Link: unlessWithheld(check.Link, withhold), Engine: engine,
	}
}

// stateOf is the state of a head with the verdict. The checks of a head that moved belong to an older head, so it is pending.
func (p PullChecks) stateOf(verdict model.CheckVerdict) string {
	switch {
	case p.Moved:
		return checksPending
	case verdict == model.ChecksFailed:
		return checksFailure
	case verdict == model.ChecksPassed, verdict == model.ChecksSkipped && p.SkippedPass:
		return checksSuccess
	}

	return checksPending
}
