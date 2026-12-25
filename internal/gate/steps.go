package gate

import (
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// Status is the result of one gate step. A step that gave no result line is unknown, never a pass.
type Status string

// The three results of a gate step.
const (
	StatusPass    Status = "pass"
	StatusFail    Status = "fail"
	StatusUnknown Status = "unknown"
)

// StepCommand is the name of the one step of a gate string. Its result is its exit code, or the state of its job on a build host.
const StepCommand = "command"

const (
	// logTail is the last bytes of a job log that a host adapter reads.
	logTail = 16384

	// fixedRoom is the part of logTail that holds the lines of a job that belong to no step: the outputs marker, the marker line of the head gate
	// and the marker line of the clone.
	fixedRoom = 256

	// markerRoom is the room of the closing block that each step takes besides its output: two line ends, the marker line of the step with a name of the
	// longest length, a code of three digits, and cutWord.
	markerRoom = len("\n\n"+stepMarker+" "+" rc=000"+cutWord+"\n") + model.MaxStepName

	// countsRoom is the room that the test counts add to a marker line.
	countsRoom = len(testsWord + "9999999" + skippedWord + "9999999")

	// testsWord and skippedWord carry the test counts of a step in its marker line: the test cases of its reports, and the skipped ones among them.
	testsWord   = " tests="
	skippedWord = " skipped="

	// NoCode is the exit code of a step that gave none: it did not run, or its marker line is missing.
	NoCode = -1
)

// OutputLimit is the most bytes of output that each step of a gate of count steps keeps: the last bytes, so that every step keeps its code and its
// output inside the logTail of a host job.
func OutputLimit(count int) int {
	return max((logTail-fixedRoom)/max(count, 1)-markerRoom, 0)
}

// hasReport reports whether a step of the project names report files.
func hasReport(project model.Project) bool {
	return slices.ContainsFunc(Specs(project), func(spec model.GateSpec) bool { return spec.Report != "" })
}

// hostLimit is the output limit of each step of a host job. A project with a report file leaves room for the test counts in each marker line.
func hostLimit(project model.Project) int {
	limit := OutputLimit(len(Specs(project)))
	if !hasReport(project) {
		return limit
	}

	return max(limit-countsRoom, 0)
}

// lastBytes returns the last limit bytes of text, without a cut character at the start.
func lastBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}

	return strings.ToValidUTF8(text[len(text)-limit:], "")
}

// Plan is every value of a project that a gate reads after its job exists: the gate string, the gate list, the report of the gate string, the build host,
// and the result of the pin check (Pins). Submit reads them once, when the job text is made. A caller records the Plan with the job and passes it to Run,
// so a run that starts again judges the job that it submitted and reads nothing from the project of the file now.
// A Plan that Submit did not make has no Pins. Run then reads the pin file once, from the project of its request.
type Plan struct {
	Gate       string           `json:"gate,omitempty"`
	Steps      []model.GateSpec `json:"steps,omitempty"`
	TestReport string           `json:"test_report,omitempty"`
	BuildHost  string           `json:"build_host,omitempty"`
	Pins       *PinCheck        `json:"pins,omitempty"`
	// Base is the base branch of a candidate head, or empty for a sync head and a landing gate.
	Base string `json:"base,omitempty"`
	// BaseSHA is the commit that the base branch named when the engine read it for the gate. The pin reads and the host job use it. A project with no repository has none.
	BaseSHA string `json:"base_sha,omitempty"`
}

// PlanOf is the plan of the project as it is now. It holds no pin check: Submit adds it.
func PlanOf(project model.Project) Plan {
	return Plan{Gate: project.Gate, Steps: slices.Clone(project.GateSteps), TestReport: project.TestReport, BuildHost: project.BuildHost}
}

// Required is the names of the steps that a merge needs when the plan holds a gate list: each spec. A gate string has no list, and asks for none.
func (p Plan) Required() []string {
	if len(p.Steps) == 0 {
		return nil
	}

	return StepNames(p.apply(model.Project{}))
}

// Empty is true for a plan that holds nothing: the plan of a job that no Submit made.
func (p Plan) Empty() bool {
	return p.Gate == "" && len(p.Steps) == 0 && p.TestReport == "" && p.BuildHost == "" && p.Pins == nil
}

// apply gives the project the gate, the list, the report of the gate string and the build host of the plan. A plan that holds none of them (a job recorded before plans) leaves the project as it is.
func (p Plan) apply(project model.Project) model.Project {
	if p.Empty() {
		return project
	}

	project.Gate, project.GateSteps, project.TestReport, project.BuildHost = p.Gate, slices.Clone(p.Steps), p.TestReport, p.BuildHost

	return project
}

// Specs is the gate list of the project: its gate_steps in order, or the one command of its gate string with the test_report of the project as its report.
func Specs(project model.Project) []model.GateSpec {
	if len(project.GateSteps) > 0 {
		return project.GateSteps
	}

	return []model.GateSpec{{Name: StepCommand, Command: project.Gate, Report: project.TestReport}}
}

// StepNames is the name of every step that a gate of the project gives: each spec. A merge needs a pass for each of them.
func StepNames(project model.Project) []string {
	var names []string

	for _, spec := range Specs(project) {
		names = append(names, spec.Name)
	}

	return names
}

// Step is one step of a gate and its result. RC is the exit code of the step, or NoCode. Output is the last bytes of what the step printed, at most
// OutputLimit of the gate, after cutNote when the start is missing. A host gate keeps the output of a step only when its job failed.
type Step struct {
	Name   string
	Status Status
	RC     int
	Output string
	// Tests is the test counts of the reports of the step, or nil for a step with no report or with reports that hold no count that beehest can trust.
	Tests *TestCount
}

// TestCount is how many tests of a step ran and how many it skipped, as its report files give them.
type TestCount struct {
	Ran     int `json:"ran"`
	Skipped int `json:"skipped"`
}

// testCount is the counts of total test cases of which skipped did not run, or nil for no test case.
func testCount(total, skipped int) *TestCount {
	if total <= 0 {
		return nil
	}

	return &TestCount{Ran: max(total-skipped, 0), Skipped: min(max(skipped, 0), total)}
}
