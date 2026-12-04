package model

import "time"

// The names of the steps that the job of a candidate head still writes for itself, until the secret scan is a step of the project. A gate list may not use them:
// the log of the job names a step by its name.
const (
	StepHeadGate = "head-gate"
	StepSecrets  = "secret-scan"
	// StepGateProgram is the step that the engine adds when the gate refuses a head that changed the gate program.
	StepGateProgram = "gate-program"
)

// MaxStepName is the most characters of the name of a gate step, so the marker line of every step fits in the log tail that a host adapter reads.
const MaxStepName = 64

// GateSpec is one step of a gate list: a name, the command line that runs it, its own time limit (zero for none: only the limit of the whole gate applies),
// and the glob of its JUnit report files. A step with a report passes only when its command exits 0 and the files that the glob matches show that tests ran.
type GateSpec struct {
	Name    string
	Command string
	Timeout time.Duration
	Report  string
}

// TimeoutSeconds is Timeout in whole seconds, rounded up, so the limit that a wrap writes is never shorter than Timeout.
func (s GateSpec) TimeoutSeconds() int64 {
	seconds := int64(s.Timeout / time.Second)
	if s.Timeout%time.Second > 0 {
		seconds++
	}

	return seconds
}

// ReportGlobs are the report globs of the gate of the project: the report of each step of its gate list that sets one, or the test_report of its gate string.
func (p Project) ReportGlobs() []string {
	var globs []string

	for _, spec := range p.GateSteps {
		if spec.Report != "" {
			globs = append(globs, spec.Report)
		}
	}

	if len(p.GateSteps) == 0 && p.TestReport != "" {
		globs = append(globs, p.TestReport)
	}

	return globs
}
