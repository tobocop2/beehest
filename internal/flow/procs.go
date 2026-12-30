package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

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
	// startTimeLimit is the longest that a kill waits for the start time of a leader. A ps that hangs would hold the stop of the engine for ever.
	startTimeLimit = 2 * time.Second
)

// groupRow is one process group of an agent run, which the agent or a server of its CLI leads: its id, the start time of its leader, the systemd scope that
// holds the leader and the attempt that owns it. The unit is empty for a leader that runs in no scope.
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

// drop forgets the group of the attempt that pid leads, and kills none: the runner stopped it.
func (g *groups) drop(a *attempt, pid int) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.rows = slices.DeleteFunc(g.rows, func(row groupRow) bool { return row.attempt == a && row.pgid == pid })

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

// killAll kills every group that kill proves and stops the scope of every row this process recorded, all rows at the same time, and empties the file except
// for the rows whose scope did not stop. A scope that does not stop is in reaped.failed, and does not stop the shutdown. The next start tries its stop again.
// A row that stays belongs to no attempt, so the release of its attempt does not drop it.
func (g *groups) killAll(ctx context.Context) (reaped, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	var done reaped

	ends := g.endAll(ctx)
	kept := g.rows[:0]

	for i, row := range g.rows {
		if ends[i].failed != nil {
			row.attempt = nil
			kept = append(kept, row)
		}

		done.join(ends[i])
	}

	g.rows = kept

	return done, g.write()
}

// endAll ends every row at the same time, so that a stop that hangs delays no other row.
func (g *groups) endAll(ctx context.Context) []rowEnd {
	ends := make([]rowEnd, len(g.rows))

	var wait sync.WaitGroup

	for i, row := range g.rows {
		wait.Go(func() { ends[i] = g.end(ctx, row) })
	}

	wait.Wait()

	return ends
}

// kill kills the group of the row when its leader runs with the start time of the row, and reports whether it did. The error names the processes that are left
// after the kill. The id alone proves nothing, because the
// system uses it again: a group whose leader is gone or has another start time stays. The read outlives the end of ctx, so a shutdown still kills.
func (r groupRow) kill(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeLimit)
	defer cancel()

	started, err := proc.StartTime(ctx, r.pgid)

	if err != nil || started != r.started {
		return false, nil
	}

	err = proc.KillGroupID(r.pgid)

	var left *proc.LeftError
	if errors.As(err, &left) {
		return true, left
	}

	return err == nil, nil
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

// reaped is what reap did: the count of groups it killed, the id of each group that it left alone and that still has a process, the failure of each scope
// that it could not stop, and the processes that a kill left running.
type reaped struct {
	killed  int
	left    []int
	failed  error
	running error
}

// join adds the failures of the end of one row.
func (r *reaped) join(end rowEnd) {
	r.failed = errors.Join(r.failed, end.failed)
	r.running = errors.Join(r.running, end.running)
}

// rowEnd is what the end of one row did: whether it killed the group, the processes that the kill left, and the scope that did not stop.
type rowEnd struct {
	killed          bool
	running, failed error
}

// add counts the end of one row. A scope that stopped held every process of the row, so a group that lives after that stop is a group of another program.
func (r *reaped) add(row groupRow, end rowEnd) {
	r.join(end)

	switch {
	case end.killed:
		r.killed++
	case (row.unit == "" || end.failed != nil) && proc.GroupLives(row.pgid):
		r.left = append(r.left, row.pgid)
	}
}

// reap stops the scopes and kills the groups that an earlier worker left in the file, then empties the file.
// It kills only a group that kill proves. A scope has a name that no other process has, so its stop needs no such check.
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

// reapRows ends the row of each line of the file text and returns what it did. A line that does not parse is skipped.
func (g *groups) reapRows(ctx context.Context, text string) reaped {
	var done reaped

	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		row, ok := parseRow(line)
		if !ok {
			continue
		}

		done.add(row, g.end(ctx, row))
	}

	return done
}

// end kills the group of the row, then stops its scope. The group goes first, because the stop of a scope can hang.
func (g *groups) end(ctx context.Context, row groupRow) rowEnd {
	killed, running := row.kill(ctx)

	return rowEnd{killed: killed, running: running, failed: g.stopUnit(ctx, row.unit)}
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
