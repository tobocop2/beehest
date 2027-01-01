package proc

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	// treeWait is the time in which a kill can start a look at the process table, and the time that ps has for its answer.
	treeWait = 2 * time.Second
	// outputWait is the time after the end of ps in which a child of it can still hold the output open.
	outputWait = time.Second
	// KillLimit is the longest that KillGroupID takes: the last look starts when treeWait is over, and it takes treeWait and outputWait.
	KillLimit = 2*treeWait + outputWait
	// endReserve is the part of KillLimit that the last look leaves for the end of its ps.
	endReserve = 100 * time.Millisecond
	// treePoll is the time between two looks at the process table.
	treePoll = 2 * time.Millisecond
	// movingStates are the first letters that ps gives a process which can still run its own code. A stopped, dead or blocked process has another one.
	movingStates = "RSI"
	zombieState  = "Z"
)

// process is one row of the process table.
type process struct {
	pid, parent, group int
	state              string
}

// KillGroupID sends SIGKILL to the process group with the given id, to each group that a child of a member leads, such as the group of `timeout`, and to
// the groups below these. It fails with ESRCH when no member is left, and with a *LeftError when processes are left after it or it cannot tell. The job is
// stopped first, so that it starts nothing more.
func KillGroupID(pgid int) error {
	end := time.Now().Add(KillLimit)

	if err := syscall.Kill(-pgid, syscall.SIGSTOP); err != nil {
		return err
	}

	tree := endChildGroups(pgid)

	killErr := syscall.Kill(-pgid, syscall.SIGKILL)
	if tree.sure() {
		return killErr
	}

	// The looks were not sure of the end, so one more look follows, also after a last kill that failed.
	if err := tree.lookAfter(end); err != nil {
		return err
	}

	return killErr
}

// LeftError says what a kill of a process group could not end: the processes that still ran at its last look, or why it could not look.
type LeftError struct {
	Group int
	PIDs  []int
	Err   error
}

// Error names the processes and asks the user to stop them.
func (e *LeftError) Error() string {
	if len(e.PIDs) == 0 {
		return fmt.Sprintf("cannot tell whether the kill of the process group %d ended every process, so look at the process list: %v", e.Group, e.Err)
	}

	return fmt.Sprintf("after the kill of the process group %d these processes still run, so stop them yourself: %s", e.Group, strings.Trim(fmt.Sprint(e.PIDs), "[]"))
}

// Unwrap returns why the last look failed, or nil.
func (e *LeftError) Unwrap() error { return e.Err }

// leftKey is the context key of the function that WithLeft stores.
type leftKey struct{}

// WithLeft returns a context that carries note. A group command that is killed under it gives note the *LeftError of its kill.
func WithLeft(ctx context.Context, note func(error)) context.Context {
	return context.WithValue(ctx, leftKey{}, note)
}

// KillGroupNoted is KillGroup for a caller that goes on either way: processes that are left go to the function of WithLeft and are no error.
func KillGroupNoted(ctx context.Context, cmd *exec.Cmd) error {
	err := KillGroup(cmd)

	var left *LeftError
	if !errors.As(err, &left) {
		return err
	}

	// A context value is untyped, and a context with no function gives nil.
	if note, found := ctx.Value(leftKey{}).(func(error)); found {
		note(left)
	}

	return nil
}

// endChildGroups kills the groups below the stopped job until they are empty. It starts no look after treeWait, and a group that is only stopped by then is
// killed too.
func endChildGroups(pgid int) *jobTree {
	tree := &jobTree{job: pgid, groups: map[int]bool{}, held: map[int]bool{}}

	for end := time.Now().Add(treeWait); time.Now().Before(end) && !tree.done; time.Sleep(treePoll) {
		tree.done = tree.ended()
	}

	for group := range tree.held {
		_ = syscall.Kill(-group, syscall.SIGKILL) //nolint:errcheck // ESRCH means nothing was left to kill
	}

	return tree
}

// sure reports whether the looks saw the end of the job: they ended on their own, ps answered each one, and the last two looks showed nothing that runs, or
// no group was stopped and left without a second look.
func (t *jobTree) sure() bool { return t.done && !t.blind && (t.settled || len(t.held) == 0) }

// lookAfter looks until no process of the job and of its groups runs, and signals none. Its deadline ends the look that would pass end.
func (t *jobTree) lookAfter(end time.Time) error {
	groups, left := t.known(), &LeftError{Group: t.job}

	for last := end.Add(-outputWait - endReserve); ; time.Sleep(treePoll) {
		table, err := processTable(earlier(time.Now().Add(treeWait), last))
		if err != nil {
			if left.PIDs == nil {
				left.Err = err
			}

			return left
		}

		if left.PIDs = alive(table, groups); len(left.PIDs) == 0 {
			return nil
		}
	}
}

// known returns the group of the job, each group of the last look and each group that is stopped and not killed.
func (t *jobTree) known() map[int]bool {
	groups := map[int]bool{t.job: true}
	maps.Copy(groups, t.found)
	maps.Copy(groups, t.held)

	return groups
}

// alive returns the sorted ids of the processes of the groups that did not end.
func alive(table []process, groups map[int]bool) []int {
	var ids []int

	for _, p := range table {
		if groups[p.group] && !p.dead() {
			ids = append(ids, p.pid)
		}
	}

	slices.Sort(ids)

	return ids
}

// earlier returns the first of the two times.
func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}

	return b
}

// jobTree is what the looks at the process table know about a stopped job. A group stays known between the looks, because ps can leave out a dead leader
// whose group still has a member. The groups in held are stopped and not killed yet.
type jobTree struct {
	job    int
	groups map[int]bool
	held   map[int]bool
	clean  []int
	// found holds each group that had a process at the last look.
	found map[int]bool
	// done is true once the looks ended on their own, blind once a look had no answer, and settled once two looks in a row showed nothing that runs.
	done, blind, settled bool
}

// ended takes one look and kills what runs. A kill can miss a process that starts at that moment, and one look can miss it too, so the end is two looks in
// a row with the same processes and none that runs. It is also the end when the table cannot be read, or when the job has no live member: nothing holds the
// numbers of the groups then.
func (t *jobTree) ended() bool {
	table, err := processTable(time.Now().Add(treeWait))
	t.blind = err != nil

	if t.blind || !t.lives(table) {
		return true
	}

	t.addGroups(table)

	seen, running := t.look(table)
	if len(running) > 0 {
		t.clean = nil
		t.signal(table, running)

		return false
	}

	t.settled, t.clean = slices.Equal(seen, t.clean), seen

	return t.settled
}

// lives reports whether the group of the job has a live member.
func (t *jobTree) lives(table []process) bool {
	return slices.ContainsFunc(table, func(p process) bool { return p.group == t.job && !p.dead() })
}

// signal kills the running groups when the job stands still, and only stops a busy one. A job that still moves is stopped again and its groups are
// forgotten, because it can have reaped their leaders.
func (t *jobTree) signal(table []process, running []int) {
	if slices.Contains(running, t.job) {
		clear(t.groups)

		_ = syscall.Kill(-t.job, syscall.SIGSTOP) //nolint:errcheck // the next look shows what is left

		return
	}

	busy := busyGroups(table, running)

	for _, group := range running {
		if busy[group] {
			t.held[group] = true
			_ = syscall.Kill(-group, syscall.SIGSTOP) //nolint:errcheck // the next look shows what is left

			continue
		}

		delete(t.held, group)

		_ = syscall.Kill(-group, syscall.SIGKILL) //nolint:errcheck // the next look shows what is left
	}
}

// busyGroups returns the groups that cannot end yet. A group with a member that moves can start one more group, and the end of a group with a running group
// below it hides whose child that one is.
func busyGroups(table []process, running []int) map[int]bool {
	groups, busy := groupsByID(table), map[int]bool{}

	for _, p := range table {
		if p.moves() {
			busy[p.group] = true
		}

		if p.pid == p.group && slices.Contains(running, p.group) {
			busy[groups[p.parent]] = true
		}
	}

	return busy
}

// groupsByID returns the group of each process in the table.
func groupsByID(table []process) map[int]int {
	groups := map[int]int{}
	for _, p := range table {
		groups[p.pid] = p.group
	}

	return groups
}

// look returns the sorted ids of the processes in the known groups, and which of these groups run.
func (t *jobTree) look(table []process) (seen, running []int) {
	t.found = map[int]bool{}

	for _, p := range table {
		if !t.groups[p.group] {
			continue
		}

		seen = append(seen, p.pid)
		t.found[p.group] = true

		if p.runs(t.job) {
			running = append(running, p.group)
		}
	}

	slices.Sort(seen)
	slices.Sort(running)

	return seen, slices.Compact(running)
}

// addGroups adds the group of the job and the id of each child of a member of a known group, which is a group when the child leads one. It drops a known
// group whose leader is no such child: on macOS a stopped parent can still reap its child, so the system can give the number of an empty group to a stranger.
func (t *jobTree) addGroups(table []process) {
	for _, p := range table {
		delete(t.groups, p.pid)
	}

	t.groups[t.job] = true
	groups := groupsByID(table)

	for grows := true; grows; {
		grows = false

		for _, p := range table {
			if t.groups[groups[p.parent]] && !t.groups[p.pid] {
				t.groups[p.pid], grows = true, true
			}
		}
	}
}

// runs reports whether a member of the job moves, or whether a process of another group lives.
func (p process) runs(pgid int) bool {
	if p.group == pgid {
		return p.moves()
	}

	return !p.dead()
}

// moves reports whether the process can still run its own code.
func (p process) moves() bool { return strings.ContainsAny(p.state[:1], movingStates) }

// dead reports whether the process ended and only its parent still has to read its status.
func (p process) dead() bool { return strings.HasPrefix(p.state, zombieState) }

// processTable reads the process table with ps.
//
//nolint:contextcheck,nolintlint // the kill runs after the context of its caller ended; contextcheck reads this line itself, so nolintlint sees no use of it
func processTable(end time.Time) ([]process, error) {
	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=,stat=")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = outputWait

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("read the process table: %w", err)
	}

	return parseProcesses(string(out))
}

// parseProcesses reads the lines that ps prints, one process on each.
func parseProcesses(text string) ([]process, error) {
	var table []process

	for line := range strings.Lines(text) {
		var p process
		if _, err := fmt.Sscan(line, &p.pid, &p.parent, &p.group, &p.state); err != nil {
			return nil, fmt.Errorf("read the process table line %q: %w", line, err)
		}

		table = append(table, p)
	}

	return table, nil
}
