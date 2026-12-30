package flow

import (
	"cmp"
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
)

// agentSlot is the queue and the login of an agent of this engine. item and run name it, and pid is its process, 0 while the engine knows none.
// started is true once the agent step runs its body, and stuck for an agent that was told to stop and did not stop within the stop limit.
type agentSlot struct {
	queue, login, item, run string
	pid                     int
	started, stuck          bool
}

// agentSlots holds the agents that this engine runs, also the ones whose step ended at the stop limit and gave its slot back to the queue of the library.
type agentSlots struct {
	mu               sync.Mutex
	running, waiting map[*agentSlot]bool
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
// when such agents fill the limit of the login, or ceiling, the highest value that inAll can reach, so that no wait helps. Otherwise a waits.
func (p *agentSlots) take(a *agentSlot, perLogin, inAll, ceiling int) (taken bool, stuck *agentSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.waiting, a)

	login, queue := p.countBeside(a)
	if stuck := filledByStuck(login, queue, perLogin, ceiling); stuck != nil {
		return false, stuck
	}

	if login.all >= perLogin || queue.all >= inAll {
		p.wait(a)

		return false, nil
	}

	p.list(a)

	return true, nil
}

// filledByStuck returns an agent that did not stop when such agents fill the limit of the login or the ceiling over all logins, and otherwise nil.
func filledByStuck(login, queue agentSlotCount, perLogin, ceiling int) *agentSlot {
	switch {
	case login.stopless >= perLogin:
		return &login.stuck
	case queue.stopless >= ceiling:
		return &queue.stuck
	}

	return nil
}

// wait adds a to the agents that wait for a slot. The caller holds the lock.
func (p *agentSlots) wait(a *agentSlot) {
	if p.waiting == nil {
		p.waiting = map[*agentSlot]bool{}
	}

	p.waiting[a] = true
}

// stopWait removes a from the agents that wait.
func (p *agentSlots) stopWait(a *agentSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.waiting, a)
}

// waitingIn is the number of agent steps that wait for a slot of the queue.
func (p *agentSlots) waitingIn(queue string) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	n := 0

	for a := range p.waiting {
		if a.queue == queue {
			n++
		}
	}

	return n
}

// start marks that the body of the step of a runs: its end frees the slot.
func (p *agentSlots) start(a *agentSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()

	a.started = true
}

// leaveUnstarted frees the slot of a step that ran no body.
func (p *agentSlots) leaveUnstarted(a *agentSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !a.started {
		delete(p.running, a)
	}
}

// ran records the process of the agent of a.
func (p *agentSlots) ran(a *agentSlot, pid int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	a.pid = pid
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

// markStuck marks that the agent of a did not stop, and returns what names it.
func (p *agentSlots) markStuck(a *agentSlot) agentSlot {
	p.mu.Lock()
	defer p.mu.Unlock()

	a.stuck = true

	return *a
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

// ceilingInAll is the highest value that limitInAll can reach for the queue.
func (e *Engine) ceilingInAll(queue string) int {
	if queue == reviewsQueueName {
		return e.maxReviewConcurrent
	}

	return e.maxConcurrent
}

// named is the order to stop the process of the agent, with its number when the engine knows it.
func (a agentSlot) named() string {
	if a.pid == 0 {
		return "Stop the process of that agent"
	}

	return fmt.Sprintf("Stop the process of that agent (process %d)", a.pid)
}

// takeAgentSlot returns when the agent of the phase has a slot. A working agent is waited for, and so is the rise of the adaptive limit. An agent that
// did not stop is not: when such agents fill the limit of the login or the ceiling over all logins, the step ends with an error that names one of them.
func (e *Engine) takeAgentSlot(ctx context.Context, in PhaseInput) (*agentSlot, error) {
	slot := &agentSlot{queue: agentQueueName(in.NoEdits), login: in.Login, item: in.Item, run: in.Run}

	defer e.slots.stopWait(slot)

	for {
		taken, stuck := e.slots.take(slot, e.perLogin, e.limitInAll(slot.queue), e.ceilingInAll(slot.queue))

		switch {
		case taken:
			return slot, nil
		case stuck != nil:
			return nil, e.programRuns(in.Run, "the agent of item %s in run %s was told to stop, did not stop within %s and still runs, so this agent step does not start beside it. %s", stuck.item, stuck.run, e.stopLimit(), stuck.named())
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

	e.slots.start(slot)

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
		stuck := e.slots.markStuck(slot)

		return PhaseOutput{}, e.programRuns(stuck.run, "the agent of item %s in run %s was told to stop, did not stop within %s and still runs. %s", stuck.item, stuck.run, e.stopLimit(), stuck.named())
	}
}

// result returns what the body returned. A panic of the body goes on in the step, which the library records.
func (a agentReturn) result() (PhaseOutput, error) {
	if a.panicked != nil {
		panic(a.panicked) //nolint:forbidigo // the panic of the body, moved back to the goroutine of the step
	}

	return a.out, a.err
}
