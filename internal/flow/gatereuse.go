package flow

import (
	"context"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/model"
)

// gateStatuses reads and posts the beehest/gate status of a commit on the forge of a project.
// GatePassed says whether the newest beehest/gate status of the commit that the account of the engine posted is a success that carries the digest of the gate key.
// A status of another account never counts, and neither does a status with another digest or none. A project that cannot post or read statuses has no such status:
// the answer is false with no error. A failed read is an error, never false.
// PostPassed sets a success status that carries the digest on the commit. A project that cannot post one posts none, with no error.
type gateStatuses interface {
	GatePassed(ctx context.Context, project, sha, digest string) (bool, error)
	PostPassed(ctx context.Context, project, sha, digest string) error
}

// earlierPass finds the pass of a gate with the key on the forge: a green beehest/gate status on the head of the key, from the account of the engine,
// that carries the digest of the key. It returns the steps of the gate as passes. An empty key finds nothing. A build with no status reader finds nothing.
// A failed read finds nothing, and the gate then runs, which is the safe side.
func (e *Engine) earlierPass(ctx context.Context, key GateKey, project string) ([]GateStep, bool) {
	if key.ID == "" || key.Head == "" || e.deps.GateStatus == nil {
		return nil, false
	}

	passed, err := e.deps.GateStatus.GatePassed(ctx, project, key.Head, model.GateKeyDigest(key.ID))
	if err != nil {
		e.logger.WarnContext(ctx, "could not read the beehest/gate status, so the gate runs: "+err.Error(), "head", key.Head)

		return nil, false
	}

	if !passed {
		return nil, false
	}

	return e.passedSteps(project), true
}

// passedSteps gives every step of the gate of the project as a pass.
func (e *Engine) passedSteps(project string) []GateStep {
	var steps []GateStep
	for _, name := range gatepkg.StepNames(e.facts(project)) {
		steps = append(steps, GateStep{Name: name, Status: passStatus})
	}

	return steps
}

// postPassed posts the green beehest/gate status of a gate that passed on the head with the key id, so a later gate with the same key reuses it.
// A build with no status reader posts none. A failed post is a warning: the gate result stands, and a later gate runs.
func (e *Engine) postPassed(ctx context.Context, project, head, id string) {
	if e.deps.GateStatus == nil {
		return
	}

	if err := e.deps.GateStatus.PostPassed(ctx, project, head, model.GateKeyDigest(id)); err != nil {
		e.logger.WarnContext(ctx, "could not post the beehest/gate status, so a later gate runs: "+err.Error(), "head", head)
	}
}
