package flow

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
)

// callPlace is the place of an agent call in the workflow files. A walk that skips or adds a call at another place does not change it.
type callPlace struct {
	// At is the position of each call of the chain that reached the agent call, the outermost first, such as workflow.star:4:8>lib.star:9:14.
	At string `json:"at"`
	// Label is the name keyword of the call.
	Label string `json:"label,omitempty"`
	// Nth counts the calls with this chain and this label in the walk, from 1.
	Nth int `json:"nth"`
	// Loop is true when the chain passes through a loop, so the walk can reach the call more than once.
	Loop bool `json:"loop,omitempty"`
}

// nextPlace returns the place of the agent call that the script makes now, and counts it.
func (s *script) nextPlace(label string) callPlace {
	stack := s.thread.CallStack()
	positions := model.FilePositions(stack)
	names := make([]string, len(positions))

	for i, position := range positions {
		names[i] = position.String()
	}

	// The last frame is the agent builtin. Another builtin below it, such as sorted with a key, calls its function once for each element.
	viaBuiltin := len(stack)-len(positions) > 1
	place := callPlace{At: strings.Join(names, ">"), Label: label, Loop: viaBuiltin || slices.ContainsFunc(positions, s.sources.InLoop)}
	s.places[place]++
	place.Nth = s.places[place]

	return place
}

// noteLoops marks each line of an agent call in a loop whose result a resume of the run kept: its last agent run is a kept one.
func noteLoops(row dbos.WorkflowStatus, lines []StepLine) error {
	ended, err := endedAgentsOf(row)

	for i, line := range lines {
		if len(line.phases) > 0 && ended.keptInLoop(line.phases[len(line.phases)-1]) {
			lines[i].LoopNote = fmt.Sprintf("A resume kept the result of this step, and the step is in a loop. If two rounds of the loop ask the same, it can be the result of another round. "+
				"Compare it with the work of this round. To run the step again, end the run and run beehest fork %s --from %q", row.ID, line.Name)
		}
	}

	return err
}

// keptInLoop reports whether a resume dropped the records of the agent run, so that a call took it again, and its call is in a loop.
func (e endedAgents) keptInLoop(id string) bool { return e[id].Step != "" && e[id].Place.Loop }
