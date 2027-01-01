package flow

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
)

// errLeft is the error of a stop that did not wait for all work of its engine.
var errLeft = errors.New("the stop left work that had not ended, and no other engine starts on this state folder or its database before that work or this process ends")

// outliving holds the calls that can go on after the end of their run, because the run returns at the stop limit. Such a call still writes into the state folder.
type outliving struct {
	ended sync.WaitGroup
	mu    sync.Mutex
	names map[*string]bool
}

// begin adds a call with its name for a person. The function that it returns takes the call off when it has returned.
func (o *outliving) begin(name string) (end func()) {
	o.ended.Add(1)
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.names == nil {
		o.names = map[*string]bool{}
	}

	o.names[&name] = true

	return func() {
		defer o.ended.Done()
		o.mu.Lock()
		defer o.mu.Unlock()

		delete(o.names, &name)
	}
}

// left is errLeft with the names of the calls that go on.
func (o *outliving) left() error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if len(o.names) == 0 {
		return errLeft
	}

	var names []string
	for name := range maps.Keys(o.names) {
		names = append(names, *name)
	}

	slices.Sort(names)

	return fmt.Errorf("%w: %s", errLeft, strings.Join(names, ", "))
}
