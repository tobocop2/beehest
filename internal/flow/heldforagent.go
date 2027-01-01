package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/proc"
)

// The worktree and the claim of a canceled run stay while an agent of the run lives. The cancel mark stays too, so each tick and each start looks again.

// heldText says that the worktree and the claim of a canceled run stay for the agent.
func heldText(run string, agent *agentSlot) string {
	return fmt.Sprintf("run %s is canceled, and %s. The worktree and the claim of item %s stay until that process ends. %s to free them", run, agent.state(), agent.item, agent.named())
}

// withAgent adds to the refusal of a claim the first of the agents of the item that runs, so the user reads which process a canceled run waits for.
func withAgent(refused error, agents ...*agentSlot) error {
	agent := cmp.Or(agents...)
	if agent == nil {
		return refused
	}

	return fmt.Errorf("%w%s An agent of item %s runs, and a canceled run keeps its item until its agent ends. %s", refused, fullStop(refused), agent.item, agent.named())
}

// fullStop returns the full stop that the text of err lacks before the next sentence.
func fullStop(err error) string {
	if strings.HasSuffix(err.Error(), ".") {
		return ""
	}

	return "."
}

// ofRun returns the agent of the item that runs for the run, or one of any run that did not stop, or nil.
func (p *agentSlots) ofRun(project, item, run string) *agentSlot {
	return p.find(project, item, func(a *agentSlot) bool { return a.run == run || a.stuck })
}

// ofItem returns an agent of the item that runs, or nil.
func (p *agentSlots) ofItem(project, item string) *agentSlot {
	return p.find(project, item, func(*agentSlot) bool { return true })
}

// find returns an agent of the item that runs and that match accepts, or nil.
func (p *agentSlots) find(project, item string, match func(*agentSlot) bool) *agentSlot {
	p.mu.Lock()
	defer p.mu.Unlock()

	for a := range p.running {
		if a.project == project && a.item == item && match(a) {
			found := *a

			return &found
		}
	}

	return nil
}

// leftAgent returns the agent of the item that an earlier engine left and that did not provably end, or nil.
func (g *groups) leftAgent(ctx context.Context, project, item string) *agentSlot {
	pid, state := g.leftOf(ctx, project, item)
	if state == leaderGone {
		return nil
	}

	return &agentSlot{project: project, item: item, pid: pid, unproved: state == leaderUnknown}
}

// recordedAgent returns the agent of the item that the process file of the state folder names and that did not provably end, or nil.
// It is for a caller that runs no engine.
func recordedAgent(ctx context.Context, dir, project, item string) (*agentSlot, error) {
	g := &groups{path: groupsFile(dir)}

	text, err := g.read()
	if err != nil {
		return nil, err
	}

	g.rows = parseRows(text)

	return g.leftAgent(ctx, project, item), nil
}

// noteHeld records on the cancel mark of the run that its give-back waited for an agent, and reports whether the mark did not say so before.
// A mark of another claim stays as it is.
func noteHeld(view storeView, dir, id, owner string) (first bool, err error) {
	err = underOwners(dir, func() error {
		mark, set, err := readCancel(view, id)
		if err != nil || !set || mark.ofOther(owner) || mark.Held {
			return err
		}

		mark.Held, first = true, true

		return dbos.SetWorkflowAttributes(view.flow, id, map[string]any{cancelAttribute: mark}, dbos.WithMergeAttributes()) //nolint:wrapcheck // the caller names the run
	})

	return first, err
}

// renewHeld renews the claim of a canceled attempt, which no run renews any more. An attempt that recorded no token has no claim to renew.
func (c *Client) renewHeld(ctx context.Context, a *attempt) error {
	owner, err := releaseOwner(c.flow, a)
	if errors.Is(err, errNoOwner) || (err == nil && c.give.Beats == nil) {
		return nil
	}

	if err != nil {
		return err
	}

	bound, cancel := c.give.limit(ctx)
	defer cancel()

	_, err = c.give.Beats.Beat(bound, a.in.Project, owner)

	return err //nolint:wrapcheck // the caller logs it with the run
}

// awaitOldAgent waits while an agent of the item runs and a canceled run keeps the item for it, for at most the stop limit, and names the agent as the agent step does.
// An agent that did not stop is not waited for: the claim refuses and names it.
func (e *Engine) awaitOldAgent(ctx context.Context, project, item, self string) error {
	var wait itemWait

	for {
		before := cmp.Or(e.procs.leftAgent(ctx, project, item), e.slots.ofItem(project, item))
		if before == nil || before.stuck || !e.otherMarked(ctx, item, self) {
			return nil
		}

		if e.tellWait(before, &wait, "Run "+self+" of the item waits for its end before it takes the item") >= e.stopLimit() {
			return nil
		}

		if err := proc.Sleep(ctx, cmp.Or(e.deps.Clock.Poll, releasePoll)); err != nil {
			return err
		}
	}
}

// heldForAgent returns the agent that keeps the canceled attempt from its give-back, or nil. It renews the claim and notes the wait on the mark.
// first is true when the mark did not note a wait before.
func (e *Engine) heldForAgent(ctx context.Context, a *attempt) (agent *agentSlot, first bool) {
	agent = cmp.Or(e.procs.leftAgent(ctx, a.in.Project, a.in.Item), e.slots.ofRun(a.in.Project, a.in.Item, a.id))
	if agent == nil {
		return nil, false
	}

	client := e.asClient()
	if err := client.renewHeld(ctx, a); err != nil {
		e.logger.WarnContext(ctx, "cannot renew the claim of a canceled run whose agent still runs; beehest tries again", "run", a.id, "error", err)
	}

	first, err := noteHeld(viewOf(dbos.WithoutCancel(e.ctx), e.dir), e.dir, a.id, a.owner)
	if err != nil {
		e.logger.WarnContext(ctx, "cannot update the cancel mark of a run", "run", a.id, "error", err)
	}

	return agent, first
}

// sayHeld says on the terminal and in the log that a canceled run keeps its item.
func (e *Engine) sayHeld(ctx context.Context, a *attempt, agent *agentSlot) {
	text := heldText(a.id, agent)

	e.progress.say("%s", text)
	e.logger.WarnContext(ctx, text)
}

// awaitAgentEnd returns true when no agent keeps the canceled attempt from its give-back, and false when the tick stops first.
// It says what it waits for after the same part of the stop limit as the step of the agent.
func (e *Engine) awaitAgentEnd(ctx context.Context, a *attempt, stop <-chan struct{}) bool {
	notice := time.After(e.stopLimit() / stopNoticePart)

	for {
		agent, _ := e.heldForAgent(ctx, a)
		if agent == nil {
			return true
		}

		select {
		case <-stop:
			return false
		case <-notice:
			e.sayHeld(ctx, a, agent)
		case <-time.After(cmp.Or(e.deps.Clock.Poll, tickInterval)):
		}
	}
}
