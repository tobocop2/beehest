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

// agentSlot is the queue and the login of an agent. project, item and run name it, and pid is its process, 0 while the engine knows none. An agent that an
// earlier engine left has no run.
// started is true once the agent step runs its body, and stuck for an agent that was told to stop and did not stop within the stop limit. unproved is true
// for a process that an earlier engine recorded and whose start time cannot be read, so it can also be another program.
type agentSlot struct {
	queue, login, project, item, run string
	pid                              int
	started, stuck, unproved         bool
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

// take lists a when no other agent of its item runs, its login runs fewer than perLogin agents and its queue fewer than inAll. Otherwise it returns the agent
// that a is behind: the other agent of its item, or one that did not stop when such agents fill the limit of the login, or ceiling, the highest value that
// inAll can reach, so that no wait helps. With no such agent a waits for a place.
func (p *agentSlots) take(a *agentSlot, perLogin, inAll, ceiling int) (taken bool, before *agentSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.waiting, a)

	login, queue := p.countBeside(a)
	if before := cmp.Or(p.ofItem(a), filledByStuck(login, queue, perLogin, ceiling)); before != nil {
		return false, before
	}

	if login.all >= perLogin || queue.all >= inAll {
		p.wait(a)

		return false, nil
	}

	p.list(a)

	return true, nil
}

// ofItem returns the agent that runs for the item of a, whatever its run, queue and login, or nil. The caller holds the lock.
func (p *agentSlots) ofItem(a *agentSlot) *agentSlot {
	for other := range p.running {
		if other.project == a.project && other.item == a.item {
			found := *other

			return &found
		}
	}

	return nil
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
	if queue != reviewsQueueName && e.adaptive() {
		return int(e.adaptiveLimit.Load())
	}

	return e.ceilingInAll(queue)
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
	switch {
	case a.unproved:
		return fmt.Sprintf("Look at process %d. If it is that agent, stop it", a.pid)
	case a.pid == 0:
		return "Stop the process of that agent"
	default:
		return fmt.Sprintf("Stop the process of that agent (process %d)", a.pid)
	}
}

// who names the agent for a person.
func (a agentSlot) who() string {
	if a.run == "" {
		return fmt.Sprintf("an agent of item %s that an earlier start of beehest left", a.item)
	}

	return fmt.Sprintf("the agent of item %s in run %s", a.item, a.run)
}

// state says that the agent runs, or that beehest cannot tell.
func (a agentSlot) state() string {
	if a.unproved {
		return fmt.Sprintf("process %d can be %s, and beehest cannot read its start time", a.pid, a.who())
	}

	return a.who() + " still runs"
}

// itemWait is the wait of an agent step for the end of another agent of its item: when it began, zero for no wait, and whether the terminal named it.
type itemWait struct {
	since time.Time
	told  bool
}

// takeAgentSlot returns when the agent of the phase has a slot. Another agent of its item is waited for, at most the stop limit, because two agents never work
// in one worktree. A working agent of another item is waited for, and so is the rise of the adaptive limit. An agent that
// did not stop is not: when such agents fill the limit of the login or the ceiling over all logins, the step ends with an error that names one of them.
func (e *Engine) takeAgentSlot(ctx context.Context, in PhaseInput) (*agentSlot, error) {
	slot := &agentSlot{queue: agentQueueName(in.NoEdits), login: in.Login, project: in.Project, item: in.Item, run: in.Run}

	defer e.slots.stopWait(slot)

	var wait itemWait

	for {
		taken, before := e.tryAgentSlot(ctx, slot)
		if taken {
			return slot, nil
		}

		if err := e.waitBehind(slot, before, &wait); err != nil {
			return nil, err
		}

		if err := proc.Sleep(ctx, cmp.Or(e.deps.Clock.Poll, trustPoll)); err != nil {
			return nil, err
		}
	}
}

// tryAgentSlot is take with the limits of now. An agent of the item that an earlier engine left counts as an agent of the item.
func (e *Engine) tryAgentSlot(ctx context.Context, slot *agentSlot) (taken bool, before *agentSlot) {
	if left := e.procs.leftAgent(ctx, slot.project, slot.item); left != nil {
		return false, left
	}

	return e.slots.take(slot, e.perLogin, e.limitInAll(slot.queue), e.ceilingInAll(slot.queue))
}

// waitBehind returns nil while the step of slot waits on, and the error that ends its wait. before is the agent that take returned, nil for a wait for a place.
func (e *Engine) waitBehind(slot, before *agentSlot, wait *itemWait) error {
	switch {
	case before == nil:
		*wait = itemWait{}

		return nil
	case before.stuck:
		return e.programRuns(slot.run, "%s was told to stop, did not stop within %s and still runs, so this agent step does not start beside it. %s", before.who(), e.stopLimit(), before.named())
	default:
		return e.waitForItem(slot, before, wait)
	}
}

// waitForItem says on the terminal what the step of slot waits for, and returns the error of the wait at the stop limit.
func (e *Engine) waitForItem(slot, before *agentSlot, wait *itemWait) error {
	if e.tellWait(before, wait, "The next agent step of the item, in run "+slot.run+", waits for its end") < e.stopLimit() {
		return nil
	}

	return e.programRuns(slot.run, "%s after a wait of %s, so this agent step does not start beside it. %s", before.state(), e.stopLimit(), before.named())
}

// tellWait returns how long the wait for the agent before lasts. It says on the terminal once what waits for the agent, a part of the stop limit after the start of the wait (stopNoticePart).
func (e *Engine) tellWait(before *agentSlot, wait *itemWait, who string) time.Duration {
	if wait.since.IsZero() {
		wait.since = time.Now()
	}

	limit, waited := e.stopLimit(), time.Since(wait.since)

	if !wait.told && waited >= limit/stopNoticePart {
		wait.told = true

		e.progress.say("%s. %s, for at most %s. %s to go on", before.state(), who, limit, before.named())
	}

	return waited
}

// agentReturn is how the body of an agent step ended.
type agentReturn struct {
	out      PhaseOutput
	err      error
	panicked any
}

// enterSlot counts the agent step as running and as work that a stop waits for. The function that it returns ends both.
func (e *Engine) enterSlot(slot *agentSlot) (leave func()) {
	e.slots.start(slot)

	returned := e.outliving.begin(slot.who())

	return func() {
		defer returned()

		e.slots.leave(slot)
	}
}

// startAgentBody runs body in its own goroutine and sends how it ended. The slot is free when body returns, also with a panic.
func (e *Engine) startAgentBody(ctx context.Context, slot *agentSlot, body func() (PhaseOutput, error)) <-chan agentReturn {
	ends := make(chan agentReturn, 1)

	leave := e.enterSlot(slot)

	go func() {
		var end agentReturn

		defer func() { ends <- end }()
		defer leave()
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
