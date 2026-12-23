package gate

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/tobocop2/beehest/internal/model"
)

// cutNote is the first line of the output of a step whose start did not fit in OutputLimit.
const cutNote = "The start of this output is cut.\n"

// stepOutputOf is the part of an output that a Step keeps: the last limit bytes. cutNote comes first when the start is missing here, or was cut before.
func stepOutputOf(output string, limit int, cut bool) string {
	if cut || len(output) > limit {
		return cutNote + lastBytes(output, limit)
	}

	return output
}

// failedOutputs is the output of each step that is not a pass, under the name of the step and its exit code, so the report of a failed gate says what each step printed
// wherever its lines stand in the log. A step with no exit code did not run and has no output.
func failedOutputs(steps []Step) string {
	var report strings.Builder

	for _, step := range steps {
		if step.Status != StatusPass && step.RC != NoCode {
			fmt.Fprintf(&report, "\n== %s (exit code %d) ==\n%s\n", step.Name, step.RC, step.Output)
		}
	}

	return report.String()
}

// localReport is the report of a local gate that ran every step. A red list gives the outputs of its failed steps. A gate string gives the end of its output, and so does a list that passed.
func localReport(ran specRun) string {
	if allPass(ran.steps) {
		return tail(ran.output)
	}

	if len(ran.steps) == 1 {
		return endOf(ran.output)
	}

	return strings.TrimPrefix(failedOutputs(ran.steps), "\n")
}

// jobReport is what the log of a failed job says about its steps: the output of each failed step, and the steps that ran past their timeout.
// A log that names no such step, such as one with no marker line, gives the end of the log.
func jobReport(log string, project model.Project, steps []Step) string {
	if report := failedOutputs(steps) + timedOutReport(log, project); report != "" {
		return report
	}

	return "\n" + endOf(log)
}

// endOf returns the last bytes of the output within reportLimit. A shell that beehest runs keeps no more than reportLimit bytes, less a cut character at the start,
// so an output of that size starts with a line that names the limit.
func endOf(output string) string {
	if len(output) <= reportLimit-utf8.UTFMax {
		return output
	}

	note := fmt.Sprintf("Only the last %d bytes of the output are kept.\n", reportLimit)

	return note + lastBytes(output, reportLimit-len(note))
}
