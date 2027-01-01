package gate

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tobocop2/beehest/internal/model"
)

// cutNote is the first line of the output of a step whose start did not fit in OutputLimit.
const cutNote = model.CutNote

// stepOutputOf is the part of an output that a Step keeps: the last limit bytes. cutNote comes first when the start is missing here, or was cut before.
func stepOutputOf(output string, limit int, cut bool) string {
	if cut || len(output) > limit {
		return cutNote + lastBytes(output, limit)
	}

	return output
}

// part is one output of a report under its heading.
type part struct {
	heading, output string
}

// failedOutputs is the output of each step that is not a pass, under the name of the step and its exit code, so the report of a failed gate says what each step printed
// wherever its lines stand in the log. A step with no exit code did not run and has no output.
func failedOutputs(steps []Step) []part {
	var parts []part

	for _, step := range steps {
		if step.Status != StatusPass && step.RC != NoCode {
			parts = append(parts, part{heading: fmt.Sprintf("\n== %s (exit code %d) ==\n", step.Name, step.RC), output: step.Output})
		}
	}

	return parts
}

// joined writes the parts within room bytes. The outputs share the room: an output that is shorter than its share leaves the rest to the longer ones.
func joined(parts []part, room int) string {
	sizes := make([]int, 0, len(parts))

	for _, p := range parts {
		room -= len(p.heading) + len(cutNote) + len("\n")
		sizes = append(sizes, len(strings.TrimPrefix(p.output, cutNote)))
	}

	limit := shareOf(sizes, max(room, 0))

	var report strings.Builder

	for _, p := range parts {
		output, cut := strings.CutPrefix(p.output, cutNote)
		report.WriteString(p.heading + stepOutputOf(output, limit, cut) + "\n")
	}

	return report.String()
}

// shareOf is the limit of each output, so that outputs of these sizes fit in the room together. It is reportLimit when every output fits whole.
func shareOf(sizes []int, room int) int {
	slices.Sort(sizes)

	for i, size := range sizes {
		share := room / (len(sizes) - i)
		if size > share {
			return share
		}

		room -= size
	}

	return reportLimit
}

// localReport is the report of a local gate that ran every step. A red list gives the outputs of its failed steps. A gate string gives the end of its output, and so does a list that passed.
// The outputs of a red list are whole here: only the failed steps share the limit of the report, and not every step of the list as in Step.Output.
func localReport(ran specRun) string {
	if allPass(ran.steps) {
		return tail(ran.output)
	}

	if len(ran.steps) == 1 {
		return endOf(ran.output)
	}

	steps := slices.Clone(ran.steps)
	for i := range steps {
		steps[i].Output = ran.outputs[i]
	}

	return strings.TrimPrefix(joined(failedOutputs(steps), reportLimit), "\n")
}

// printedReport is localReport with only what the commands of the steps printed.
func printedReport(ran specRun) string {
	ran.output, ran.outputs = ran.bare, ran.bareOutputs

	return localReport(ran)
}

// printedInLog is what the commands of the failed steps printed, as the log of a job holds it above the marker line of each step. The rest of a log holds the
// lines of the job itself, which name folders of a machine, so a log with no failed step gives nothing.
func printedInLog(log string, project model.Project) string {
	parts := failedOutputs(stepMarkerResults(log, project))
	if len(parts) == 1 && len(Specs(project)) == 1 {
		return endOf(parts[0].output)
	}

	return strings.TrimPrefix(joined(parts, reportLimit), "\n")
}

// headRoom is the part of reportLimit for the sentence about the failed job, which comes before jobReport.
const headRoom = 512

// jobReport is what the log of a failed job says about its steps: the output of each failed step, the steps that ran past their timeout, and the names of the steps with no result.
// A log that names no failed step and no such timeout, such as one with no marker line, gives the end of the log. So does a failed step with no output:
// a step that prints a marker line itself loses its output, and the log still holds it.
func jobReport(log string, project model.Project, steps []Step) string {
	parts, timedOut := failedOutputs(steps), timedOutReport(log, project)
	if len(parts) == 0 && timedOut == "" {
		return "\n" + endOf(log)
	}

	if slices.ContainsFunc(steps, func(s Step) bool { return s.Status == StatusFail && s.Output == "" }) {
		parts = append(parts, part{heading: "\n== the end of the log ==\n", output: log})
	}

	notes := timedOut + noResult(steps)

	return joined(parts, reportLimit-headRoom-len(notes)) + notes
}

// noResult names the steps that gave no result, so a report about a failed step does not hide them.
func noResult(steps []Step) string {
	var names []string

	for _, step := range steps {
		if step.Status == StatusUnknown && step.RC == NoCode {
			names = append(names, step.Name)
		}
	}

	if len(names) == 0 {
		return ""
	}

	return "\nThese steps gave no result: " + strings.Join(names, ", ") + ".\n"
}

// endOf returns the last bytes of the output within reportLimit. A shell that beehest runs keeps no more than reportLimit bytes, less a cut character at the start,
// so an output of that size starts with a line that names the limit.
func endOf(output string) string {
	if len(output) <= reportLimit-utf8.UTFMax {
		return output
	}

	note := model.KeptNote(reportLimit)

	return note + lastBytes(output, reportLimit-len(note))
}
