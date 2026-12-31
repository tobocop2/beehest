package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	stepmod "github.com/tobocop2/beehest/internal/step"
)

// printSteps writes the steps of one run: one line each by default, or one JSON object.
func printSteps(stdout io.Writer, client Steering, id string, asJSON bool) error {
	view, err := client.Steps(id)
	if err != nil {
		return err
	}

	if asJSON {
		return json.NewEncoder(stdout).Encode(view)
	}

	for _, step := range view.Steps {
		// A failed write to stdout has no recovery.
		_, _ = fmt.Fprintln(stdout, stepLine(step))
	}

	_, _ = fmt.Fprintln(stdout, runLine(view))

	return nil
}

// printLanes writes the lanes of one item across its runs: one line each by default, or one JSON object.
// A line is the run id, then the line of the step, so the label of the lane and the fields that decide the flow read as in the view of one run.
func printLanes(stdout io.Writer, client Steering, item string, asJSON bool) error {
	view, err := client.Lanes(item)
	if err != nil {
		return err
	}

	if asJSON {
		return json.NewEncoder(stdout).Encode(view)
	}

	for _, lane := range view.Lanes {
		// A failed write to stdout has no recovery.
		_, _ = fmt.Fprintln(stdout, lane.Run+"\t"+stepLine(lane.StepLine))
	}

	return nil
}

// runLine is the last line of the view: the word run, the state of the run and, for a run that failed, the error that the store keeps for it.
// A run that fails outside a step has no failed step, so this line holds the cause.
func runLine(view flow.RunSteps) string {
	columns := []string{"run", string(view.State)}

	if view.Error != "" {
		columns = append(columns, "error="+strconv.Quote(model.OneLine(view.Error)))
	}

	return strings.Join(columns, "\t")
}

// stepLine describes one step: its name, start time, duration and outcome, then the fields that decide the flow. A field the step lacks is left out.
func stepLine(step flow.StepLine) string {
	columns := []string{step.Name, startOf(step.Started), spanOf(step.Seconds), step.State}

	if fields := stepFields(step); len(fields) > 0 {
		columns = append(columns, strings.Join(fields, " "))
	}

	return strings.Join(columns, "\t")
}

// rewroteWord is "yes" for an agent that rewrote the history, and empty otherwise.
func rewroteWord(rewrote bool) string {
	if rewrote {
		return "yes"
	}

	return ""
}

// stepFields lists the fields of a step as `name=value`, in a fixed order.
func stepFields(step flow.StepLine) []string {
	fields := appendResult(nil, step)
	fields = appendText(fields, stepmod.NameLabel, step.Label)
	fields = appendText(fields, stepmod.NameLogin, step.Login)
	fields = appendText(fields, stepmod.NameModel, step.Model)
	fields = appendText(fields, stepmod.NameStop, step.Stop)
	fields = appendText(fields, stepmod.NameTry, tryWord(step.Try))

	fields = appendText(fields, stepmod.NameVerdict, step.Verdict)
	fields = appendText(fields, stepmod.NameHead, step.Head)
	fields = appendText(fields, stepmod.NameRewrote, rewroteWord(step.Rewrote))

	if step.Passed != nil {
		fields = append(fields, stepmod.NameGate+"="+gateWord(*step.Passed), gateSteps(step.Gate))
		fields = appendGateRecord(fields, step)
	}

	return appendProblems(fields, step)
}

// tryWord is the try of a step as text, or "" for a step with one try.
func tryWord(try int) string {
	if try == 0 {
		return ""
	}

	return strconv.Itoa(try)
}

// appendResult adds what a program gave back: its exit code, then the fields that the module of its slot class read from its output.
func appendResult(fields []string, step flow.StepLine) []string {
	if step.ExitCode != nil {
		fields = append(fields, stepmod.NameExitCode+"="+strconv.Itoa(*step.ExitCode))
	}

	return appendModuleFields(fields, step.Fields)
}

// appendModuleFields adds `name=value` for each field that the module of a slot class declared, in the declared order. A text with a space or a quote is quoted.
func appendModuleFields(fields []string, given stepmod.Fields) []string {
	for _, field := range given {
		text := field.Value.String()
		if field.Value.Kind() == stepmod.KindText && (text == "" || strings.ContainsAny(text, " \t\n\"")) {
			text = strconv.Quote(text)
		}

		fields = append(fields, field.Name+"="+text)
	}

	return fields
}

// appendProblems adds the children that the step waits for, the word for an output that could not be read, the note of a step in a loop, and the error of the step.
func appendProblems(fields []string, step flow.StepLine) []string {
	fields = appendText(fields, stepmod.NameWaitsOn, strings.Join(step.WaitsOn, ","))

	if step.OutputUnreadable {
		fields = append(fields, stepmod.NameOutputUnreadable)
	}

	if step.UsageWait != nil {
		fields = append(fields, "usage_wait="+strconv.Quote(step.UsageWait.Text()))
	}

	if step.LoopNote != "" {
		fields = append(fields, stepmod.NameLoopNote+"="+strconv.Quote(step.LoopNote))
	}

	if step.Error != "" {
		fields = append(fields, stepmod.NameError+"="+strconv.Quote(model.OneLine(step.Error)))
	}

	return fields
}

// appendText adds `name=value` when the value is not empty.
func appendText(fields []string, name, value string) []string {
	if value == "" {
		return fields
	}

	return append(fields, name+"="+value)
}

// gateWord is pass or fail, the word that the gate steps use.
func gateWord(passed bool) string {
	if passed {
		return "pass"
	}

	return "fail"
}

// gateSteps lists each gate step with its status: `command:pass,tests:fail`.
func gateSteps(steps []flow.GateStep) string {
	parts := make([]string, 0, len(steps))
	for _, step := range steps {
		parts = append(parts, step.Name+":"+step.Status)
	}

	return stepmod.NameSteps + "=" + strings.Join(parts, ",")
}

// appendGateRecord adds the test counts of the steps of a gate that have them, and the host and the log of the gate.
func appendGateRecord(fields []string, step flow.StepLine) []string {
	var ran, skipped []string

	for _, one := range step.Gate {
		if one.Tests != nil {
			ran = append(ran, one.Name+":"+strconv.Itoa(one.Tests.Ran))
			skipped = append(skipped, one.Name+":"+strconv.Itoa(one.Tests.Skipped))
		}
	}

	fields = appendText(fields, "ran", strings.Join(ran, ","))
	fields = appendText(fields, "skipped", strings.Join(skipped, ","))
	fields = appendText(fields, "host", step.BuildHost)

	if strings.ContainsAny(step.Log, " \t\n\"") {
		return append(fields, "log="+strconv.Quote(step.Log))
	}

	return appendText(fields, "log", step.Log)
}

// startOf writes the start time of a step, and nothing for a step that has no recorded start.
func startOf(started time.Time) string {
	if started.IsZero() {
		return ""
	}

	return started.Format(time.RFC3339)
}

// spanOf writes a duration in whole seconds, or in milliseconds when it is under one second. It writes nothing for a step that has no duration.
func spanOf(seconds *float64) string {
	if seconds == nil {
		return ""
	}

	span := time.Duration(*seconds * float64(time.Second))
	if span >= time.Second {
		return span.Round(time.Second).String()
	}

	return span.Round(time.Millisecond).String()
}

// printPublished writes the keys that a run published: one line each, the key, a tab and the last value as JSON, or one JSON list.
func printPublished(stdout io.Writer, client Steering, id string, asJSON bool) error {
	values, err := client.Published(id)
	if err != nil {
		return err
	}

	if asJSON {
		return json.NewEncoder(stdout).Encode(values)
	}

	// A failed write to stdout has no recovery.
	if len(values) == 0 {
		_, _ = fmt.Fprintf(stdout, "run %s has published no keys\n", id)
	}

	for _, one := range values {
		_, _ = fmt.Fprintf(stdout, "%s\t%s\n", one.Key, one.Value)
	}

	return nil
}
