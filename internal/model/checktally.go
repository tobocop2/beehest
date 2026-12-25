package model

import "slices"

// CheckTally is the count of the checks of a pull request head by what the forge judged, and the required names that no check has.
// A bucket that no case names is a failure, so no unknown outcome reads as a pass.
type CheckTally struct {
	Passed                   int
	Failed, Pending, Skipped []Check
	Missing                  []string
	// Aside are the checks that are no check of the pull request. They count in no other list and not in Total.
	Aside []Check
}

// TallyChecks classifies each check by its bucket and lists each required name that no check has, once, in the order of the call. Missing is never nil.
func TallyChecks(checks []Check, require []string) CheckTally {
	var tally CheckTally

	named := map[string]bool{}

	own, aside := SplitChecks(markRequired(checks, require))
	tally.Aside = aside

	for _, check := range own {
		named[check.Name] = true

		tally.add(check)
	}

	tally.Missing = missingNames(require, named)

	return tally
}

// SplitChecks splits the checks of a head into those of the pull request and those that another event started, such as the push of a tag.
// A check with no event, or with an event of a pull request, is one of the pull request. A check of another event is set aside when
// an event of the pull request ran the same check, or when it was canceled, the forge does not require it and the head has a check
// that an event of the pull request started. A head with no such check keeps every check, so CI that runs on a push only still counts.
func SplitChecks(checks []Check) (own, aside []Check) {
	ran, pulled := pullRuns(checks)

	for _, check := range checks {
		canceled := check.Bucket == CheckCancel && !check.Required && pulled
		if check.Event != "" && !check.FromPull() && (canceled || ran[[2]string{check.Workflow, check.Name}]) {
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

// pullRuns lists, by workflow and name, the checks that an event of the pull request ran and did not skip. pulled reports that the head has any check of such an event.
func pullRuns(checks []Check) (ran map[[2]string]bool, pulled bool) {
	ran = map[[2]string]bool{}

	for _, check := range checks {
		if !check.FromPull() {
			continue
		}

		pulled = true

		if check.Bucket != CheckSkipping {
			ran[[2]string{check.Workflow, check.Name}] = true
		}
	}

	return ran, pulled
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
