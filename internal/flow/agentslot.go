package flow

import (
	"cmp"
	"context"
	"runtime/debug"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
)

// agentSlot is the queue and the login of an agent of this engine. item and run name it.
// stuck is true for an agent that was told to stop and did not stop within the stop limit.
type agentSlot struct {
	queue, login, item, run string
	stuck                   bool
}

// agentSlots holds the agents that this engine runs, also the ones whose step ended at the stop limit and gave its slot back to the queue of the library.
type agentSlots struct {
	mu      sync.Mutex
	running map[*agentSlot]bool
}

// agentSlotCount counts the agents of one login or of one queue. stuck is one of those that did not stop.
type agentSlotCount struct {
	all, stopless int
	stuck         agentSlot
}

func (c *agentSlotCount) add(a *agentSlot) {
	c.all++

	if a.stuck {
		c.stopless++
		c.stuck = *a
	}
}

// take lists a when its login runs fewer than perLogin agents and its queue fewer than inAll. It also returns an agent that did not stop,
// when such agents fill one of the two limits by themselves, so that no wait helps.
func (p *agentSlots) take(a *agentSlot, perLogin, inAll int) (taken bool, stuck *agentSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()

	login, queue := p.countBeside(a)

	switch {
	case login.stopless >= perLogin:
		return false, &login.stuck
	case queue.stopless >= inAll:
		return false, &queue.stuck
	case login.all >= perLogin || queue.all >= inAll:
		return false, nil
	}

	p.list(a)

	return true, nil
}

// list adds a to the agents that run. The caller holds the lock.
func (p *agentSlots) list(a *agentSlot) {
	if p.running == nil {
		p.running = map[*agentSlot]bool{}
	}

	p.running[a] = true
}

// countBeside counts the agents of the login of a and of its queue. The caller holds the lock.
func (p *agentSlots) countBeside(a *agentSlot) (login, queue agentSlotCount) {
	for other := range p.running {
		if other.queue == a.queue {
			queue.add(other)

			if other.login == a.login {
				login.add(other)
			}
		}
	}

	return login, queue
}

func (p *agentSlots) markStuck(a *agentSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()

	a.stuck = true
}

func (p *agentSlots) leave(a *agentSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.running, a)
}

// limitInAll is the limit over all logins that the queue holds now.
func (e *Engine) limitInAll(queue string) int {
	switch {
	case queue == reviewsQueueName:
		return e.maxReviewConcurrent
	case e.adaptive():
		return int(e.adaptiveLimit.Load())
	default:
		return e.maxConcurrent
	}
}

// takeAgentSlot returns when the agent of the phase has a slot. A working agent is waited for. An agent that did not stop is not: when such agents fill
// a limit, the step ends with an error that names one of them.
func (e *Engine) takeAgentSlot(ctx context.Context, in PhaseInput) (*agentSlot, error) {
	slot := &agentSlot{queue: agentQueueName(in.NoEdits), login: in.Login, item: in.Item, run: in.Run}

	for {
		taken, stuck := e.slots.take(slot, e.perLogin, e.limitInAll(slot.queue))

		switch {
		case taken:
			return slot, nil
		case stuck != nil:
			return nil, e.programRuns(in.Run, "the agent of item %s in run %s was told to stop, did not stop within %s and still runs, so this agent step does not start beside it. Stop the process of that agent", stuck.item, stuck.run, e.stopLimit())
		}

		if err := proc.Sleep(ctx, cmp.Or(e.deps.Clock.Poll, trustPoll)); err != nil {
			return nil, err
		}
	}
}

// agentReturn is how the body of an agent step ended.
type agentReturn struct {
	out      PhaseOutput
	err      error
	panicked any
}

// startAgentBody runs body in its own goroutine and sends how it ended. The slot is free when body returns, also with a panic.
func (e *Engine) startAgentBody(ctx context.Context, slot *agentSlot, body func() (PhaseOutput, error)) <-chan agentReturn {
	ends := make(chan agentReturn, 1)

	go func() {
		var end agentReturn

		defer func() { ends <- end }()
		defer e.slots.leave(slot)
		defer func() {
			if cause := recover(); cause != nil {
				e.logger.ErrorContext(ctx, "the agent step panicked", "item", slot.item, "run", slot.run, "panic", cause, "stack", string(debug.Stack()))
				end.panicked = cause
			}
		}()

		end.out, end.err = body()
	}()

	return ends
}

// endOrStopLimit runs body, and returns at its end, or at the stop limit after the end of told. A body that goes on past the limit keeps its slot
// until it returns, and the step ends with an error. An engine that stops waits for the end of body, so the step records no failure of its own.
func (e *Engine) endOrStopLimit(told context.Context, slot *agentSlot, body func() (PhaseOutput, error)) (PhaseOutput, error) {
	ends := e.startAgentBody(context.WithoutCancel(told), slot, body)

	select {
	case end := <-ends:
		return end.result()
	case <-told.Done():
	}

	select {
	case end := <-ends:
		return end.result()
	case <-e.ctx.Done():
		end := <-ends

		return end.result()
	case <-time.After(e.stopLimit()):
		e.slots.markStuck(slot)

		return PhaseOutput{}, e.programRuns(slot.run, "the agent of item %s in run %s was told to stop, did not stop within %s and still runs. Stop the process of that agent", slot.item, slot.run, e.stopLimit())
	}
}

// result returns what the body returned. A panic of the body goes on in the step, which the library records.
func (a agentReturn) result() (PhaseOutput, error) {
	if a.panicked != nil {
		panic(a.panicked) //nolint:forbidigo // the panic of the body, moved back to the goroutine of the step
	}

	return a.out, a.err
}
