package model

import "slices"

// CheckTally is the count of the checks of a pull request head by what the forge judged, and the required names that no check satisfies.
// A bucket that no case names is a failure, so no unknown outcome reads as a pass.
type CheckTally struct {
	Passed                   int
	Failed, Pending, Skipped []Check
	Missing                  []string
	// Aside are the checks that are no check of the pull request. They count in no other list and not in Total.
	Aside []Check
}

// TallyChecks classifies each check by its bucket and lists each required name with no check, or with only skipped ones, once, in the order of the call. Missing is never nil.
func TallyChecks(checks []Check, require []string) CheckTally {
	var tally CheckTally

	named := map[string]bool{}

	own, aside := SplitChecks(markRequired(checks, require))
	tally.Aside = aside

	for _, check := range own {
		named[check.Name] = named[check.Name] || check.Bucket != CheckSkipping

		tally.add(check)
	}

	tally.Missing = missingNames(require, named)

	return tally
}

// SplitChecks splits the checks of a head into those that count and those that a merge leaves out. Only a canceled run of another event
// than the pull request, such as the push of a tag, is left out: when a pull_request run of the same check passed, or when the forge does
// not require it and the head has a run of the pull request. A failed or running check of any event counts.
func SplitChecks(checks []Check) (own, aside []Check) {
	passed, pulled := pullRuns(checks)

	for _, check := range checks {
		if check.Bucket == CheckCancel && check.Event != "" && !check.FromPull() &&
			(passed[[2]string{check.Workflow, check.Name}] || !check.Required && pulled) {
			aside = append(aside, check)

			continue
		}

		own = append(own, check)
	}

	return own, aside
}

// markRequired gives a copy of the checks in which each name of require is marked as required.
func markRequired(checks []Check, require []string) []Check {
	marked := slices.Clone(checks)

	for i := range marked {
		marked[i].Required = marked[i].Required || slices.Contains(require, marked[i].Name)
	}

	return marked
}

// pullRuns lists, by workflow and name, the checks that a pull_request run passed. pulled reports that the head has a run of the pull request.
// A pull_request_target run is neither: by default it checks out the base branch, so it says nothing about the head.
func pullRuns(checks []Check) (passed map[[2]string]bool, pulled bool) {
	passed = map[[2]string]bool{}

	for _, check := range checks {
		if !check.FromPull() || check.Event == "pull_request_target" {
			continue
		}

		pulled = true

		if check.Event == "pull_request" && check.Bucket == CheckPass {
			passed[[2]string{check.Workflow, check.Name}] = true
		}
	}

	return passed, pulled
}

// add puts one check in the list of its bucket.
func (t *CheckTally) add(check Check) {
	switch check.Bucket {
	case CheckPass:
		t.Passed++
	case CheckPending:
		t.Pending = append(t.Pending, check)
	case CheckSkipping:
		t.Skipped = append(t.Skipped, check)
	case CheckFail, CheckCancel:
		fallthrough
	default:
		t.Failed = append(t.Failed, check)
	}
}

// missingNames lists each required name that named does not hold, once, in the order of the call. The list is never nil.
func missingNames(require []string, named map[string]bool) []string {
	missing := []string{}

	for _, name := range require {
		if !named[name] && !slices.Contains(missing, name) {
			missing = append(missing, name)
		}
	}

	return missing
}

// Total is the number of checks that the tally holds.
func (t CheckTally) Total() int {
	return t.Passed + len(t.Failed) + len(t.Pending) + len(t.Skipped)
}

// CheckVerdict is what the checks of a head say about it.
type CheckVerdict uint8

// The closed set of verdicts. Only ChecksPassed says that CI judged the head and found it good.
const (
	// ChecksNone is a head with no check.
	ChecksNone CheckVerdict = iota
	// ChecksFailed is a head with a failed or canceled check.
	ChecksFailed
	// ChecksPending is a head with a check that has no outcome yet.
	ChecksPending
	// ChecksMissing is a head on which a required name has no check, or only skipped ones.
	ChecksMissing
	// ChecksSkipped is a head whose checks are all skipped.
	ChecksSkipped
	// ChecksPassed is a head with a passed check and none of the above.
	ChecksPassed
)

// Verdict judges the tally. A failure outranks a pending check, and a pending check outranks a missing name.
func (t CheckTally) Verdict() CheckVerdict {
	switch {
	case len(t.Failed) > 0:
		return ChecksFailed
	case len(t.Pending) > 0:
		return ChecksPending
	case len(t.Missing) > 0:
		return ChecksMissing
	case t.Total() == 0:
		return ChecksNone
	case t.Passed == 0:
		return ChecksSkipped
	}

	return ChecksPassed
}
