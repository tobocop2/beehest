package inbox

import (
	"sync"
	"time"
)

// waits holds the open waits of this process. A wake only says that a look can find something: the store alone says which messages there are.
// The code is ported from dbos/internal/sysdb/notifier.go of dbos-transact-golang v1.11.0, under the license in LICENSE.dbos.
type waits struct {
	mu sync.Mutex
	// byAddress holds the waits for each address, and ends the time that each wait ends.
	byAddress map[string]map[chan struct{}]struct{}
	ends      map[chan struct{}]time.Time
}

func newWaits() *waits {
	return &waits{byAddress: map[string]map[chan struct{}]struct{}{}, ends: map[chan struct{}]time.Time{}}
}

// addressOf names the messages to a run on a topic. The trigger of the Postgres table writes the same text.
func addressOf(run, topic string) string { return run + " " + topic }

// add registers a wait for the addresses and returns the channel that a wake fills.
func (w *waits) add(addresses []string, until time.Time) chan struct{} {
	wake := make(chan struct{}, 1)

	w.mu.Lock()
	defer w.mu.Unlock()

	w.ends[wake] = until

	for _, address := range addresses {
		if w.byAddress[address] == nil {
			w.byAddress[address] = map[chan struct{}]struct{}{}
		}

		w.byAddress[address][wake] = struct{}{}
	}

	return wake
}

// remove forgets a wait, and each address that has no other wait.
func (w *waits) remove(addresses []string, wake chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()

	delete(w.ends, wake)

	for _, address := range addresses {
		delete(w.byAddress[address], wake)

		if len(w.byAddress[address]) == 0 {
			delete(w.byAddress, address)
		}
	}
}

// wake wakes the waits for an address.
func (w *waits) wake(address string) {
	w.mu.Lock()
	defer w.mu.Unlock()

	for wait := range w.byAddress[address] {
		fill(wait)
	}
}

// wakeAll wakes every wait.
func (w *waits) wakeAll() {
	w.mu.Lock()
	defer w.mu.Unlock()

	for wait := range w.ends {
		fill(wait)
	}
}

// wakeEnded wakes the waits whose time is over. The timer of a wait stands still while the machine sleeps, and the clock does not.
func (w *waits) wakeEnded(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()

	for wait, until := range w.ends {
		if !now.Before(until) {
			fill(wait)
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
