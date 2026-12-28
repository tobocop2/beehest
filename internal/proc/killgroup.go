package proc

import (
	"context"
	"fmt"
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

// KillGroupID sends SIGKILL to the process group with the given id and to each group that a direct child of a member leads, such as the group of
// `timeout`. It fails with ESRCH when no member is left. The job is stopped first, so that it starts nothing more.
func KillGroupID(pgid int) error {
	if err := syscall.Kill(-pgid, syscall.SIGSTOP); err != nil {
		return err
	}

	endChildGroups(pgid)

	return syscall.Kill(-pgid, syscall.SIGKILL)
}

// endChildGroups kills the groups that children of the stopped job lead until they are empty, for KillLimit at most.
func endChildGroups(pgid int) {
	tree := jobTree{job: pgid, groups: map[int]bool{}}

	for end := time.Now().Add(treeWait); time.Now().Before(end) && !tree.ended(); time.Sleep(treePoll) {
	}
}

// jobTree is what the looks at the process table know about a stopped job. A group stays known between the looks, because ps can leave out a dead leader
// whose group still has a member.
type jobTree struct {
	job    int
	groups map[int]bool
	clean  []int
}

// ended takes one look and kills what runs. A kill can miss a process that starts at that moment, and one look can miss it too, so the end is two looks in
// a row with the same processes and none that runs. It is also the end when the table cannot be read, or when the job has no live member: nothing holds the
// numbers of the groups then.
func (t *jobTree) ended() bool {
	table, err := processTable()
	if err != nil || !slices.ContainsFunc(table, func(p process) bool { return p.group == t.job && !p.dead() }) {
		return true
	}

	t.addGroups(table)

	seen, running := t.look(table)
	if len(running) > 0 {
		t.clean = nil
		t.signal(running)

		return false
	}

	same := slices.Equal(seen, t.clean)
	t.clean = seen

	return same
}

// signal kills the running groups when the job stands still. A job that still moves is stopped again and its groups are forgotten, because it can have
// reaped their leaders.
func (t *jobTree) signal(running []int) {
	if slices.Contains(running, t.job) {
		clear(t.groups)

		_ = syscall.Kill(-t.job, syscall.SIGSTOP) //nolint:errcheck // the next look shows what is left

		return
	}

	for _, group := range running {
		_ = syscall.Kill(-group, syscall.SIGKILL) //nolint:errcheck // the next look shows what is left
	}
}

// look returns the sorted ids of the processes in the known groups, and which of these groups run.
func (t *jobTree) look(table []process) (seen, running []int) {
	for _, p := range table {
		if !t.groups[p.group] {
			continue
		}

		seen = append(seen, p.pid)

		if p.runs(t.job) {
			running = append(running, p.group)
		}
	}

	slices.Sort(seen)
	slices.Sort(running)

	return seen, slices.Compact(running)
}

// addGroups adds the group of the job and the id of each child of a member, which is a group when the child leads one. It drops a known group whose
// leader is no child of a member: on macOS a stopped parent can still reap its child, so the system can give the number of an empty group to a stranger.
func (t *jobTree) addGroups(table []process) {
	members := map[int]bool{}
	t.groups[t.job] = true

	for _, p := range table {
		members[p.pid] = p.group == t.job
	}

	for _, p := range table {
		if members[p.parent] {
			t.groups[p.pid] = true
		} else if p.pid != t.job {
			delete(t.groups, p.pid)
		}
	}
}

// runs reports whether a member of the job moves, or whether a process of another group lives.
func (p process) runs(pgid int) bool {
	if p.group == pgid {
		return strings.ContainsAny(p.state[:1], movingStates)
	}

	return !p.dead()
}

// dead reports whether the process ended and only its parent still has to read its status.
func (p process) dead() bool { return strings.HasPrefix(p.state, zombieState) }

// processTable reads the process table with ps.
//
//nolint:contextcheck,nolintlint // the kill runs after the context of its caller ended; contextcheck reads this line itself, so nolintlint sees no use of it
func processTable() ([]process, error) {
	ctx, cancel := context.WithTimeout(context.Background(), treeWait)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=,stat=")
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
