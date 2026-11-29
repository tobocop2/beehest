// Package mutation is the step module that owns the slot class of the mutation command of a project.
package mutation

import "github.com/tobocop2/beehest/internal/step"

// Class is the slot class of the mutation command: the value of the `slots` keyword of its command call.
const Class = "mutation"

// dryLog is the whole log that a command in the class prints in a dry run: a result with no counts and the end marker.
const dryLog = "mutation-pr: not applicable: dry run\nmutation-pr: end count=0 printed=0\n"

// StepModule is the module that owns the class Class. The composition root passes it to the engine beside the flow module.
func StepModule() step.Module {
	return step.Module{Name: "mutation", Commands: []step.CommandClass{{Class: Class, Dry: step.DryAnswer{Stdout: dryLog}}}}
}
