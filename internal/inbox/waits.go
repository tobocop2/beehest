package inbox

import (
	"maps"
	"slices"
	"sync"
	"time"
)

// Wait is what one wait waits for: a message to the run on one of the topics whose number is not in Taken, until the time.
type Wait struct {
	Run    string
	Topics []string
	Taken  map[int64]bool
	Until  time.Time
}

// addresses names what the wait waits for.
func (w Wait) addresses() []string {
	all := make([]string, len(w.Topics))
	for i, topic := range w.Topics {
		all[i] = addressOf(w.Run, topic)
	}

	return all
}

// waits holds the open waits of this process. A wake only says that a look can find something: the store alone says which messages there are.
// The code is ported from dbos/internal/sysdb/notifier.go of dbos-transact-golang v1.11.0, under the license in LICENSE.dbos.
type waits struct {
	mu sync.Mutex
	// byAddress holds the channels of the waits for each address, and open what the wait of each channel waits for.
	byAddress map[string]map[chan struct{}]struct{}
	open      map[chan struct{}]Wait
}

func newWaits() *waits {
	return &waits{byAddress: map[string]map[chan struct{}]struct{}{}, open: map[chan struct{}]Wait{}}
}

// addressOf names the messages to a run on a topic. The trigger of the Postgres table writes the same text.
func addressOf(run, topic string) string { return run + " " + topic }

// add registers a wait and returns the channel that a wake fills. It keeps a copy of the taken numbers, because the run adds to its own set.
func (w *waits) add(wait Wait) chan struct{} {
	wake := make(chan struct{}, 1)
	wait.Taken = maps.Clone(wait.Taken)

	w.mu.Lock()
	defer w.mu.Unlock()

	w.open[wake] = wait

	for _, address := range wait.addresses() {
		if w.byAddress[address] == nil {
			w.byAddress[address] = map[chan struct{}]struct{}{}
		}

		w.byAddress[address][wake] = struct{}{}
	}

	return wake
}

// remove forgets a wait, and each address that has no other wait.
func (w *waits) remove(wake chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()

	for _, address := range w.open[wake].addresses() {
		delete(w.byAddress[address], wake)

		if len(w.byAddress[address]) == 0 {
			delete(w.byAddress, address)
		}
	}

	delete(w.open, wake)
}

// runs lists the runs that have an open wait, each once.
func (w *waits) runs() []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	all := map[string]struct{}{}
	for _, wait := range w.open {
		all[wait.Run] = struct{}{}
	}

	return slices.Collect(maps.Keys(all))
}

// wake wakes the waits for an address.
func (w *waits) wake(address string) {
	w.mu.Lock()
	defer w.mu.Unlock()

	for wait := range w.byAddress[address] {
		fill(wait)
	}
}

// wakeUnread wakes the waits for a message that did not take it.
func (w *waits) wakeUnread(msg Message) {
	w.mu.Lock()
	defer w.mu.Unlock()

	for wait := range w.byAddress[addressOf(msg.Run, msg.Topic)] {
		if !w.open[wait].Taken[msg.Seq] {
			fill(wait)
		}
	}
}

// wakeAll wakes every wait.
func (w *waits) wakeAll() {
	w.mu.Lock()
	defer w.mu.Unlock()

	for wait := range w.open {
		fill(wait)
	}
}

// wakeEnded wakes the waits whose time is over. The timer of a wait stands still while the machine sleeps, and the clock does not.
func (w *waits) wakeEnded(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()

	for wake, wait := range w.open {
		if !now.Before(wait.Until) {
			fill(wake)
		}
	}
}

// fill puts one wake in the channel of a wait. A wait that has one already needs no second.
func fill(wait chan struct{}) {
	select {
	case wait <- struct{}{}:
	default:
	}
}
