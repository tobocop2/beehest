package flow

import (
	"context"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
)

// gateStatuses reads the beehest/gate status of a commit on the forge of a project.
// GatePassed says whether the account that the engine posts as holds the newest beehest/gate status of the commit, and whether that status is a success.
// A status of another account never counts. A project that cannot post or read statuses has no such status: the answer is false with no error.
// A failed read is an error, never false.
type gateStatuses interface {
	GatePassed(ctx context.Context, project, sha string) (bool, error)
}

// earlierPass finds the pass of a gate of the head of the key on the forge: a green beehest/gate status on that commit, from the account of the engine.
// It returns the steps of the gate as passes. An empty key finds nothing. A build with no status reader finds nothing.
// A failed read finds nothing, and the gate then runs, which is the safe side.
func (e *Engine) earlierPass(ctx context.Context, key GateKey, project string) ([]GateStep, bool) {
	if key.ID == "" || key.Head == "" || e.deps.GateStatus == nil {
		return nil, false
	}

	passed, err := e.deps.GateStatus.GatePassed(ctx, project, key.Head)
	if err != nil {
		e.logger.WarnContext(ctx, "could not read the beehest/gate status, so the gate runs: "+err.Error(), "head", key.Head)

		return nil, false
	}

	if !passed {
		return nil, false
	}

	var steps []GateStep
	for _, name := range gatepkg.StepNames(e.facts(project)) {
		steps = append(steps, GateStep{Name: name, Status: passStatus})
	}

	return steps, true
}
