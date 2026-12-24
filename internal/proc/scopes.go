package proc

import (
	"log/slog"
	"sync"
)

// ScopesStart returns the answer to one question for every step of an engine run: does a step get a systemd user scope? The first call asks probe, and its answer holds for all later calls.
// A probe that fails for any cause means no: each step keeps the kill of its process group only, and log gets one warning with the cause. With enabled false the answer is no, and nothing is probed.
// After a yes, a scope that does not start is a failure of its own step.
func ScopesStart(enabled bool, probe func() error, log func() *slog.Logger) func() bool {
	return sync.OnceValue(func() bool {
		if !enabled {
			return false
		}

		err := probe()
		if err != nil {
			log().Warn("agents.reap_leftovers is on, but no systemd user scope starts, so agent steps, command steps and sandboxed gates keep the kill of the process group only", "cause", err)
		}

		return err == nil
	})
}
