package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// queueingT is a test whose scripts wait for a free slot when they ask to run in parallel, as the test binary makes them wait in a long run.
type queueingT struct {
	wait   time.Duration
	mu     sync.Mutex
	failed bool
	log    strings.Builder
}

func (q *queueingT) Skip(...any)   {}
func (q *queueingT) Verbose() bool { return false }

func (q *queueingT) Parallel() { time.Sleep(q.wait) }

func (q *queueingT) Log(args ...any) {
	q.mu.Lock()
	defer q.mu.Unlock()

	fmt.Fprintln(&q.log, args...)
}

// Logged returns everything that the script logged.
func (q *queueingT) Logged() string {
	q.mu.Lock()
	defer q.mu.Unlock()

	return q.log.String()
}

func (q *queueingT) Fatal(args ...any) {
	q.Log(args...)
	q.FailNow()
}

func (q *queueingT) FailNow() {
	q.mu.Lock()
	q.failed = true
	q.mu.Unlock()
	runtime.Goexit()
}

// Run runs the script in its own goroutine, so that a failure ends the script and not the test.
func (q *queueingT) Run(_ string, f func(testscript.T)) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(q)
	}()
	<-done
}

func (q *queueingT) Failed() bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	return q.failed
}

// scriptDirWith returns a folder that holds one script with the given text.
func scriptDirWith(t *testing.T, text string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "one.txt"), []byte(text), e2eFileMode))

	return dir
}

func TestRunWithinLimit_CountsTheLimitFromTheStartOfAScriptThatWaitedForASlot(t *testing.T) {
	t.Parallel()

	// The command runs for 0.2 s so that it is still alive when the limit has passed. A command that exits at once races the expired limit and passes by chance.
	p := testscript.Params{Dir: scriptDirWith(t, "exec sleep 0.2\n")}

	// Control: with the deadline set before the script asks for a slot, the 1.5 s wait uses the 1 s limit and the script fails.
	waiting := &queueingT{wait: 1500 * time.Millisecond}
	control := p
	control.Deadline = time.Now().Add(time.Second)
	testscript.RunT(waiting, control)
	require.True(t, waiting.Failed(), "the control script must fail when the wait counts against the limit: %s", waiting.Logged())

	q := &queueingT{wait: 1500 * time.Millisecond}

	runWithinLimit(q, p, time.Second)

	assert.False(t, q.Failed(), q.Logged())
}

func TestRunWithinLimit_FailsAScriptThatHangsPastTheLimit(t *testing.T) {
	t.Parallel()

	q := &queueingT{}
	start := time.Now()

	runWithinLimit(q, testscript.Params{Dir: scriptDirWith(t, "exec sleep 30\n")}, time.Second)

	assert.True(t, q.Failed())
	assert.Less(t, time.Since(start), 15*time.Second)
}
