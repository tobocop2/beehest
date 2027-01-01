package gate

import "github.com/tobocop2/beehest/internal/model"

// NoResult is the result of a gate of the project that ran and has no result for a reason of the machine: each step is unknown, and the report
// of the gate ends with the reason.
func NoResult(project model.Project, result Result, reason string) Result {
	return aborted(project, result.Head, result.Report+reason)
}
