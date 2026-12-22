package model

// CIOnceVar is the key of the project var that turns on one Actions run for each batch: the engine cancels the runs of lane branches and the forge runs the workflows once on the integration pull request.
const CIOnceVar = "ci_once"

// CIOnce reports whether the project sets the var ci_once to true. Any other value, and a missing key, is off.
func (p Project) CIOnce() bool {
	on, isBool := p.Vars[CIOnceVar].(bool) // a var is a JSON value: only a bool can turn the setting on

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
