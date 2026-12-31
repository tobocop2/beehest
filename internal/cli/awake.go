package cli

import (
	"fmt"
	"io"
	"runtime"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
)

// awakeEvery is how often beehest serve reads whether a run is active.
const awakeEvery = 2 * time.Second

// wakeKeeper holds or frees the sleep lock as the engine says, until stop.
type wakeKeeper struct {
	// mu orders each use of the lock against stop.
	mu    sync.Mutex
	lock  *proc.SleepLock
	ended chan struct{}
}

// keepAwake holds the sleep lock while the engine has an active run. The returned function frees it and never waits for a read that hangs.
func (f flowCommands) keepAwake(stderr io.Writer, engine Runner) func() {
	keeper := &wakeKeeper{ended: make(chan struct{}), lock: proc.NewSleepLock(runtime.GOOS, f.env["PATH"], func(line string) {
		// A failed write to stderr has no recovery.
		_, _ = fmt.Fprintln(stderr, "beehest serve: "+line)
	})}

	go keeper.follow(engine)

	return keeper.stop
}

func (k *wakeKeeper) follow(engine Runner) {
	tick := time.NewTicker(awakeEvery)
	defer tick.Stop()

	for k.read(engine) {
		select {
		case <-k.ended:
			return
		case <-tick.C:
		}
	}
}

// read takes one reading of the engine and applies it to the lock. It reports false after stop.
func (k *wakeKeeper) read(engine Runner) bool {
	// A read that fails leaves the lock as it is, and the next one decides.
	active, err := engine.Active()

	k.mu.Lock()
	defer k.mu.Unlock()

	select {
	case <-k.ended:
		return false
	default:
	}

	switch {
	case err != nil:
	case active:
		k.lock.Hold()
	default:
		k.lock.Release()
	}

	return true
}

func (k *wakeKeeper) stop() {
	k.mu.Lock()
	defer k.mu.Unlock()

	close(k.ended)
	k.lock.Release()
}
