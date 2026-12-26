package model

// CIOnceVar is the key of the project var that turns on one Actions run for each batch: the engine cancels the runs of lane branches and the forge runs the workflows once on the integration pull request.
const CIOnceVar = "ci_once"

// AllowNoChecksVar is the key of the project var that lets a pull request merge when no check passed on its head: a project with no CI, or one whose path filters can skip every job.
// A list in its place names the checks that may stay skipped when a draft is marked ready.
const AllowNoChecksVar = "allow_no_checks"

// CIOnce reports whether the project sets the var ci_once to true. Any other value, and a missing key, is off.
func (p Project) CIOnce() bool { return p.isOn(CIOnceVar) }

// AllowNoChecks reports whether the project sets the var allow_no_checks to true. Any other value, and a missing key, is off.
func (p Project) AllowNoChecks() bool { return p.isOn(AllowNoChecksVar) }

// MaySkip lists the names of the checks that may stay skipped when a draft is marked ready: the texts of a list in the var allow_no_checks. Every other check must run.
func (p Project) MaySkip() []string {
	list, isList := p.Vars[AllowNoChecksVar].([]any)
	if !isList {
		return nil
	}

	var names []string

	for _, entry := range list {
		if name, isText := entry.(string); isText {
			names = append(names, name)
		}
	}

	return names
}

// isOn reports whether the project sets the var to true.
func (p Project) isOn(name string) bool {
	on, isBool := p.Vars[name].(bool) // a var is a JSON value: only a bool can turn a setting on

	return isBool && on
}

// WorkflowRun is one run of a workflow of the forge. Status and Conclusion are the words of the forge: queued, in_progress and completed for the status,
// and success or failure for the conclusion, with the word of a canceled run. A run that is not completed has no conclusion.
// Workflow names the workflow of the run. The GitHub forge gives the path of the workflow file.
type WorkflowRun struct {
	ID         int64
	Workflow   string
	HeadSHA    string
	Status     string
	Conclusion string
}
