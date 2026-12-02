// Package mutation is the step module that owns the slot class of the mutation command of a project.
package mutation

import (
	"strings"

	"github.com/tobocop2/beehest/internal/step"
)

// Class is the slot class of the mutation command: the value of the `slots` keyword of its command call.
const Class = "mutation"

// dryLog is the whole log that a command in the class prints in a dry run: a result with no counts and the end marker.
const dryLog = "mutation-pr: not applicable: dry run\nmutation-pr: end count=0 printed=0\n"

// The names of the fields that the step line of a command in the class shows, in print order.
const (
	fieldApplied  = "applied"
	fieldKilled   = "killed"
	fieldLived    = "lived"
	fieldTimedOut = "timed_out"
)

// StepModule is the module that owns the class Class. The composition root passes it to the engine beside the flow module.
func StepModule() step.Module {
	return step.Module{Name: "mutation", Commands: []step.CommandClass{{Class: Class, Dry: step.DryAnswer{Stdout: dryLog}, Line: stepLine()}}}
}

// stepLine declares the four numbers of the counts line as the fields of the step line, and reads them from the recorded output of the command.
func stepLine() *step.Line {
	return &step.Line{
		Fields: []step.FieldSpec{
			{Name: fieldApplied, Kind: step.KindInt},
			{Name: fieldKilled, Kind: step.KindInt},
			{Name: fieldLived, Kind: step.KindInt},
			{Name: fieldTimedOut, Kind: step.KindInt},
		},
		Read: readFields,
	}
}

// readFields gives the four numbers of a whole log, a zero too, and no field for any other output. A command with exit code 0 and text on its standard error has no readable log:
// the host could not read it, so the step refuses it and the line shows no numbers.
func readFields(record step.CommandRecord) ([]step.Field, error) {
	if record.RC == 0 && strings.TrimSpace(record.Stderr) != "" {
		return nil, nil
	}

	counts, whole := ReadCounts(record.Stdout)
	if !whole {
		return nil, nil
	}

	return []step.Field{
		{Name: fieldApplied, Value: step.Int(counts.Applied)},
		{Name: fieldKilled, Value: step.Int(counts.Killed)},
		{Name: fieldLived, Value: step.Int(counts.Lived)},
		{Name: fieldTimedOut, Value: step.Int(counts.TimedOut)},
	}, nil
}
