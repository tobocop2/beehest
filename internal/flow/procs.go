package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/tobocop2/beehest/internal/atomicfile"
	"github.com/tobocop2/beehest/internal/proc"
)

const (
	pgidFileName = "agents.pgid"
	pgidFileMode = 0o600
	rowFields    = 3
	rowSeparator = "\t"
	// minRowFields is the count of fields of a row that has no unit.
	minRowFields = 2
)

// groupRow is one agent process group: its id, the start time of its leader, the systemd scope that holds the agent and the attempt that owns it.
// The unit is empty for an agent that runs in no scope.
type groupRow struct {
	pgid    int
	started string
	unit    string
	attempt *attempt
}

// groups records the process group of each running agent in a file in the state folder.
// The file lets the next worker stop the scopes and kill the groups that a crashed worker left. stop stops a scope by its unit name.
type groups struct {
	mu   sync.Mutex
	path string
	rows []groupRow
	stop func(ctx context.Context, unit string) error
}

// add records the group of an agent of an attempt that started with the given pid, and the unit of the scope that holds it. An agent that already ended leaves no row.
func (g *groups) add(ctx context.Context, a *attempt, pid int, unit string) error {
	started, err := proc.StartTime(ctx, pid)
	if err != nil {
		return fmt.Errorf("read the start time of agent process %d: %w", pid, err)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.rows = append(g.rows, groupRow{pgid: pid, started: started, unit: unit, attempt: a})

	return g.write()
}

// release forgets every group of the attempt and kills none: the end of the claim context kills a live agent, and the runner kills the leftovers of one that exited.
// The file rows are crash cleanup only. It never reads an item or a run id: two runs of one item, and two attempts of one run, own different groups.
func (g *groups) release(a *attempt) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	kept := g.rows[:0]

	for _, row := range g.rows {
		if row.attempt != a {
			kept = append(kept, row)
		}
	}

	g.rows = kept

	return g.write()
}

// killAll stops the scope of every row this process recorded, kills every group, and empties the file except for the rows whose scope did not stop.
// A scope that does not stop is in reaped.failed, and does not stop the shutdown. The next start tries its stop again.
func (g *groups) killAll(ctx context.Context) (reaped, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	var done reaped

	kept := g.rows[:0]

	for _, row := range g.rows {
		stopErr := g.stopUnit(ctx, row.unit)
		if stopErr != nil {
			kept = append(kept, row)
		}

		done.failed = errors.Join(done.failed, stopErr)
		// ESRCH means the group has no member left.
		done.killed += killedCount(proc.KillGroupID(row.pgid))
	}

	g.rows = kept

	return done, g.write()
}

// killedCount is 1 for a kill that worked and 0 for an error.
func killedCount(err error) int {
	if err != nil {
		return 0
	}

	return 1
}

// write replaces the file with the rows in memory.
func (g *groups) write() error {
	var text strings.Builder

	for _, row := range g.rows {
		text.WriteString(strconv.Itoa(row.pgid) + rowSeparator + row.started + rowSeparator + row.unit + "\n")
	}

	if err := atomicfile.Write(g.path, []byte(text.String()), pgidFileMode); err != nil {
		return fmt.Errorf("write the agent process file: %w", err)
	}

	return nil
}

// reaped is what reap did: the count of groups it killed, and the failure of each scope that it could not stop.
type reaped struct {
	killed int
	failed error
}

// reap stops the scopes and kills the groups that an earlier worker left in the file, then empties the file.
// A group whose leader runs with another start time belongs to an unrelated process that reused the id: it stays. A scope has a name that no other process has, so its stop needs no such check.
// An error is the file that cannot be read or written. A scope that cannot stop is in reaped.failed, and does not stop the start.
func (g *groups) reap(ctx context.Context) (reaped, error) {
	data, err := os.ReadFile(g.path)
	if errors.Is(err, os.ErrNotExist) {
		return reaped{}, nil
	}

	if err != nil {
		return reaped{}, fmt.Errorf("read the agent process file: %w", err)
	}

	done := g.reapRows(ctx, string(data))

	g.mu.Lock()
	defer g.mu.Unlock()

	return done, g.write()
}

// reapRows stops the scope and kills the group of each line of the file text, and counts the groups it killed.
func (g *groups) reapRows(ctx context.Context, text string) reaped {
	var done reaped

	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		killed, stopErr := g.reapRow(ctx, line)
		if killed {
			done.killed++
		}

		done.failed = errors.Join(done.failed, stopErr)
	}

	return done
}

// reapRow stops the scope that one file line names, then kills the group that it names. It reports whether it killed the group, and the error of a scope that did not stop.
// A line that does not parse is skipped.
func (g *groups) reapRow(ctx context.Context, line string) (bool, error) {
	row, ok := parseRow(line)
	if !ok {
		return false, nil
	}

	stopErr := g.stopUnit(ctx, row.unit)

	if started, err := proc.StartTime(ctx, row.pgid); err == nil && started != row.started {
		return false, stopErr
	}

	return proc.KillGroupID(row.pgid) == nil, stopErr
}

// stopUnit stops the scope unit. A row with no unit has no scope to stop.
func (g *groups) stopUnit(ctx context.Context, unit string) error {
	if unit == "" {
		return nil
	}

	return g.stop(ctx, unit)
}

// parseRow reads one line of the file. It reports false for a line that has no group id. A line of two fields has no unit.
func parseRow(line string) (groupRow, bool) {
	fields := strings.SplitN(line, rowSeparator, rowFields)
	if len(fields) < minRowFields {
		return groupRow{}, false
	}

	pgid, err := strconv.Atoi(fields[0])
	if err != nil || pgid <= 0 {
		return groupRow{}, false
	}

	return groupRow{pgid: pgid, started: fields[1], unit: strings.Join(fields[minRowFields:], "")}, true
}

// groupsFile returns the path of the process file in a state folder.
func groupsFile(stateDir string) string {
	return filepath.Join(stateDir, pgidFileName)
}
