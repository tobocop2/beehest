package model

import "slices"

// CheckTally is the count of the checks of a pull request head by what the forge judged, and the required names that no check has.
// A bucket that no case names is a failure, so no unknown outcome reads as a pass.
type CheckTally struct {
	Passed                   int
	Failed, Pending, Skipped []Check
	Missing                  []string
}

// TallyChecks classifies each check by its bucket and lists each required name that no check has, once, in the order of the call. Missing is never nil.
func TallyChecks(checks []Check, require []string) CheckTally {
	var tally CheckTally

	named := map[string]bool{}

	for _, check := range checks {
		named[check.Name] = true

		tally.add(check)
	}

	tally.Missing = missingNames(require, named)

	return tally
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

// missingNames lists each required name that no check has, once, in the order of the call. The list is never nil.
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
