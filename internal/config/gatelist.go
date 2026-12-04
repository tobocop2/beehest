package config

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
)

// stepName is the name of a gate step. It is a plain word, so the host job can write it into a marker line.
var stepName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// gateList is the gate_steps argument: a dict of step names to command lines. The dict keeps its order, and the steps run in that order.
type gateList []model.GateSpec

// Unpack stores a dict of strings in the order of the dict. It refuses any other value.
func (l *gateList) Unpack(v starlark.Value) error {
	dict, ok := v.(*starlark.Dict)
	if !ok {
		return fmt.Errorf("got %s, want a dict of step names to commands", v.Type())
	}

	*l = nil

	for _, item := range dict.Items() {
		spec, err := stepSpec(item[0], item[1])
		if err != nil {
			return err
		}

		*l = append(*l, spec)
	}

	return nil
}

// stepSpec reads one entry of the dict: a step name and a command, or a step name and a dict with the keys `command`, `report` and `timeout`.
func stepSpec(key, value starlark.Value) (model.GateSpec, error) {
	name, ok := starlark.AsString(key)
	if !ok {
		return model.GateSpec{}, fmt.Errorf("the entry %s holds a %s as its name, want a step name", key.String(), key.Type())
	}

	if command, isText := starlark.AsString(value); isText {
		return model.GateSpec{Name: name, Command: command}, nil
	}

	dict, isDict := value.(*starlark.Dict)
	if !isDict {
		return model.GateSpec{}, fmt.Errorf("the step %q holds a %s, want a command or a dict with `command`, `report` and `timeout`", name, value.Type())
	}

	return dictSpec(name, dict)
}

// dictSpec reads the dict form of a step. It refuses a key other than `command`, `report` and `timeout`, and a dict with no `command`.
func dictSpec(name string, dict *starlark.Dict) (model.GateSpec, error) {
	fields, err := dictFields(name, dict)
	if err != nil {
		return model.GateSpec{}, err
	}

	text, ok := starlark.AsString(fields.command)
	if !ok {
		return model.GateSpec{}, fmt.Errorf("the step %q needs a `command` that is a string", name)
	}

	limit, err := stepTimeout(name, fields.timeout)
	if err != nil {
		return model.GateSpec{}, err
	}

	report, err := stepReport(name, fields.report)

	return model.GateSpec{Name: name, Command: text, Timeout: limit, Report: report}, err
}

// stepFields holds the values of the keys `command`, `report` and `timeout` of a step dict. A key that is not there leaves its value nil.
type stepFields struct {
	command, report, timeout starlark.Value
}

// dictFields reads the keys of a step dict and refuses any key other than `command`, `report` and `timeout`.
func dictFields(name string, dict *starlark.Dict) (stepFields, error) {
	var fields stepFields

	for _, item := range dict.Items() {
		switch key, _ := starlark.AsString(item[0]); key {
		case "command":
			fields.command = item[1]
		case "report":
			fields.report = item[1]
		case "timeout":
			fields.timeout = item[1]
		default:
			return stepFields{}, fmt.Errorf("the step %q has the key %s, want only `command`, `report` and `timeout`", name, item[0].String())
		}
	}

	return fields, nil
}

// stepReport reads the `report` of a step: the glob of its JUnit report files, a string that is not blank. A step with no `report` has no report check.
func stepReport(name string, value starlark.Value) (string, error) {
	if value == nil {
		return "", nil
	}

	text, ok := starlark.AsString(value)
	if !ok || blank(text) {
		return "", fmt.Errorf("the `report` of the step %q must be a glob for the JUnit XML files of the step, such as \"reports/*.xml\"", name)
	}

	return text, nil
}

// stepTimeout reads the `timeout` of a step: a duration of at least one second, such as "10m". A step with no `timeout` has no limit of its own.
func stepTimeout(name string, value starlark.Value) (time.Duration, error) {
	if value == nil {
		return 0, nil
	}

	text, ok := starlark.AsString(value)
	if !ok {
		return 0, fmt.Errorf("the `timeout` of the step %q holds a %s, want a duration string such as \"10m\"", name, value.Type())
	}

	parsed, err := time.ParseDuration(text)
	if err != nil || parsed < time.Second {
		return 0, fmt.Errorf("the `timeout` of the step %q must be a duration of at least 1s, such as \"10m\"; got `%s`", name, text)
	}

	return parsed, nil
}

// MaxGateSteps is the most steps that a gate list holds. Each step keeps its code and its output inside the last bytes of the log that a host adapter reads.
const MaxGateSteps = 96

// gateKeys checks the gate of a project. A gate string needs a test_report. A gate list needs at least one step with a report, at most MaxGateSteps steps,
// and no test_report: the report is a key of each step.
func gateKeys(raw rawProject) error {
	if len(raw.GateSteps) == 0 {
		return errors.Join(requireText(raw.At, "gate", raw.Gate), testReport(raw))
	}

	if err := listShape(raw); err != nil {
		return err
	}

	for _, spec := range raw.GateSteps {
		if err := checkSpec(raw, spec); err != nil {
			return err
		}
	}

	if !slices.ContainsFunc(raw.GateSteps, func(spec model.GateSpec) bool { return spec.Report != "" }) {
		return refuseAt(raw.At, "no step of `gate_steps` sets `report`. A gate with no test count passes when it exits 0 with no test. Set `report` on the step that runs the tests to a glob for its JUnit XML files, for example {\"command\": ..., \"report\": \"reports/*.xml\"}.")
	}

	return nil
}

// listShape refuses a gate list that sets a gate string or a test_report next to it, or holds more than MaxGateSteps steps.
func listShape(raw rawProject) error {
	if raw.Gate != "" {
		return refuseAt(raw.At, "`gate` and `gate_steps` are both set. Set one of them: `gate_steps` lists the steps of the gate, each with its own command.")
	}

	if raw.TestReport.Set {
		return refuseAt(raw.At, "`test_report` is set next to `gate_steps`. Move the glob to the `report` key of the step that runs the tests: {\"command\": ..., \"report\": %q}.", raw.TestReport.Value)
	}

	if len(raw.GateSteps) > MaxGateSteps {
		return refuseAt(raw.At, "`gate_steps` holds %d steps. A gate list holds at most %d steps.", len(raw.GateSteps), MaxGateSteps)
	}

	return nil
}

// engineSteps are the names that the job of a candidate head writes for itself, until the secret scan is a step of the project. A gate list may not use them:
// the log of the job names a step by its name.
func engineSteps() []string {
	return []string{model.StepHeadGate, model.StepSecrets, model.StepGateProgram}
}

// checkSpec refuses a step with a name that is not a plain word, a name over MaxStepName characters, an engine name, or a blank command. The dict has no repeated name.
func checkSpec(raw rawProject, spec model.GateSpec) error {
	switch {
	case !stepName.MatchString(spec.Name):
		return refuseAt(raw.At, "`gate_steps` has the step name %q. Use letters, digits, dot, underscore and hyphen, and start with a letter or a digit.", spec.Name)
	case len(spec.Name) > model.MaxStepName:
		return refuseAt(raw.At, "`gate_steps` has the step name %q of %d characters. A step name holds at most %d characters. Shorten the name.", spec.Name, len(spec.Name), model.MaxStepName)
	case slices.Contains(engineSteps(), spec.Name):
		return refuseAt(raw.At, "`gate_steps` names a step %q. The gate job of a candidate head takes that name. Rename the step.", spec.Name)
	case blank(spec.Command):
		return refuseAt(raw.At, "`gate_steps` step %q has a blank command. Write the command or remove the step.", spec.Name)
	}

	return nil
}
