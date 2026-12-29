package flow

import (
	"cmp"
	"context"
	"runtime/debug"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
)

// agentPlace is the queue and the login of an agent of this engine. item and run name it.
// stuck is true for an agent that was told to stop and did not stop within the stop limit.
type agentPlace struct {
	queue, login, item, run string
	stuck                   bool
}

// agentPlaces holds the agents that this engine runs, also the ones whose step ended at the stop limit and gave its place back to the queue of the library.
type agentPlaces struct {
	mu      sync.Mutex
	running map[*agentPlace]bool
}

// placeCount counts the agents of one login or of one queue. stuck is one of those that did not stop.
type placeCount struct {
	all, stopless int
	stuck         agentPlace
}

func (c *placeCount) add(a *agentPlace) {
	c.all++

	if a.stuck {
		c.stopless++
		c.stuck = *a
	}
}

// take lists a when its login runs fewer than perLogin agents and its queue fewer than inAll. It also returns an agent that did not stop,
// when such agents fill one of the two limits by themselves, so that no wait helps.
func (p *agentPlaces) take(a *agentPlace, perLogin, inAll int) (taken bool, stuck *agentPlace) {
	p.mu.Lock()
	defer p.mu.Unlock()

	var login, queue placeCount

	for other := range p.running {
		if other.queue == a.queue {
			queue.add(other)

			if other.login == a.login {
				login.add(other)
			}
		}
	}

	switch {
	case login.stopless >= perLogin:
		return false, &login.stuck
	case queue.stopless >= inAll:
		return false, &queue.stuck
	case login.all >= perLogin || queue.all >= inAll:
		return false, nil
	}

	if p.running == nil {
		p.running = map[*agentPlace]bool{}
	}

	p.running[a] = true

	return true, nil
}

func (p *agentPlaces) markStuck(a *agentPlace) {
	p.mu.Lock()
	defer p.mu.Unlock()

	a.stuck = true
}

func (p *agentPlaces) leave(a *agentPlace) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.running, a)
}

// count is the number of agents that run.
func (p *agentPlaces) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return len(p.running)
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

// takeAgentPlace returns when the agent of the phase has a place. A working agent is waited for. An agent that did not stop is not: when such agents fill
// a limit, the step ends with an error that names one of them.
func (e *Engine) takeAgentPlace(ctx context.Context, in PhaseInput) (*agentPlace, error) {
	place := &agentPlace{queue: agentQueueName(in.NoEdits), login: in.Login, item: in.Item, run: in.Run}

	for {
		taken, stuck := e.places.take(place, e.perLogin, e.limitInAll(place.queue))

		switch {
		case taken:
			return place, nil
		case stuck != nil:
			return nil, e.programRuns(in.Run, "the agent of item %s in run %s was told to stop, did not stop within %s and still runs, so this agent step does not start beside it. Stop the process of that agent", stuck.item, stuck.run, e.stopLimit())
		}

		if err := proc.Sleep(ctx, cmp.Or(e.deps.Clock.Poll, trustPoll)); err != nil {
			return nil, err
		}
	}
}

// agentEnd is how the body of an agent step ended.
type agentEnd struct {
	out      PhaseOutput
	err      error
	panicked any
}

// endOrStopLimit runs body, and returns at its end, or at the stop limit after the end of told. A body that goes on past the limit keeps its place
// until it returns, and the step ends with an error. An engine that stops waits for the end of body, so the step records no failure of its own.
func (e *Engine) endOrStopLimit(told context.Context, place *agentPlace, body func() (PhaseOutput, error)) (PhaseOutput, error) {
	ends := make(chan agentEnd, 1)

	go func() {
		var end agentEnd

		defer func() { ends <- end }()
		defer e.places.leave(place)
		defer func() {
			if cause := recover(); cause != nil {
				e.logger.Error("the agent step panicked", "item", place.item, "run", place.run, "panic", cause, "stack", string(debug.Stack()))
				end.panicked = cause
			}
		}()

		end.out, end.err = body()
	}()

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
		e.places.markStuck(place)

		return PhaseOutput{}, e.programRuns(place.run, "the agent of item %s in run %s was told to stop, did not stop within %s and still runs. Stop the process of that agent", place.item, place.run, e.stopLimit())
	}
}

// result returns what the body returned. A panic of the body goes on in the step, which the library records.
func (a agentEnd) result() (PhaseOutput, error) {
	if a.panicked != nil {
		panic(a.panicked) //nolint:forbidigo // the panic of the body, moved back to the goroutine of the step
	}

	return a.out, a.err
}
