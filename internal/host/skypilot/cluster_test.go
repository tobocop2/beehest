package skypilot

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// neverEnds is a job command whose job stays RUNNING in the fake cluster until a cancel.
const neverEnds = "tail -f /dev/null"

const sshDropped = 255 // the exit status of ssh for a link that dropped

// fakeJob is one job in the queue of the fake cluster. It runs until the second read of the queue, then takes its final status.
type fakeJob struct {
	name, command, status, final string
	reads                        int
}

// fakeCluster is a SkyPilot cluster in memory: the sky command line and the ssh command line over one state.
// A job starts RUNNING. The second read of the queue gives its final status, unless a cancel came first.
type fakeCluster struct {
	mu        sync.Mutex
	mode      hosttest.Mode
	up        bool
	launches  int
	draining  bool
	queueDown bool
	jobs      []*fakeJob
	skyCalls  [][]string
	sshCalls  [][]string
}

// newFakeCluster returns a cluster that is not up.
func newFakeCluster(mode hosttest.Mode) *fakeCluster { return &fakeCluster{mode: mode} }

type commandFunc func(args []string) model.CommandResult

func (f commandFunc) Run(_ context.Context, args []string) model.CommandResult { return f(args) }

func (c *fakeCluster) sky() proc.Runner { return commandFunc(c.runSky) }

func (c *fakeCluster) ssh() proc.Runner { return commandFunc(c.runSSH) }

func failed(text string) model.CommandResult { return model.CommandResult{ExitCode: 1, Stderr: text} }

func ok(out string) model.CommandResult { return model.CommandResult{Stdout: out} }

// hash is the cluster_hash of the cluster that is up: one for each launch of a cluster that was not up.
func (c *fakeCluster) hash() string { return fmt.Sprintf("hash-%d", c.launches) }

func (c *fakeCluster) skyCalled(word string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(slices.DeleteFunc(slices.Clone(c.skyCalls), func(call []string) bool { return call[0] != word }))
}

func (c *fakeCluster) setQueueDown(down bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.queueDown = down
}

// retire takes the cluster away, as a spot take-back does.
func (c *fakeCluster) retire() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.up, c.draining, c.jobs = false, false, nil
}

// jobsNamed is the number of jobs of the fake cluster that have the name and are not canceled.
func (c *fakeCluster) jobsNamed(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(slices.DeleteFunc(slices.Clone(c.jobs), func(job *fakeJob) bool { return job.name != name || job.status == jobCancelStatus }))
}

// jobStatus is the status of the job with the number, or NONE.
func (c *fakeCluster) jobStatus(number int) string {
	c.mu.Lock()
	defer c.mu.Unlock()

	if number < 1 || number > len(c.jobs) {
		return "NONE"
	}

	return c.jobs[number-1].status
}

func (c *fakeCluster) runSky(args []string) model.CommandResult {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.skyCalls = append(c.skyCalls, slices.Clone(args))

	if c.mode == hosttest.Broken {
		return failed("sky: broken")
	}

	switch args[0] {
	case "launch":
		if !c.up {
			c.up, c.launches, c.jobs = true, c.launches+1, nil
		}

		return ok("")
	case "down":
		c.up, c.draining = false, false

		return ok("")
	case "status":
		if !c.up {
			return ok("[]\n")
		}

		return ok(fmt.Sprintf(`[{"name": %q, "status": "UP", "cluster_hash": %q}]`, clusterName, c.hash()))
	}

	return c.runJobCommand(args)
}

// runJobCommand answers the sky calls that need the cluster to be up and the queue to be readable.
func (c *fakeCluster) runJobCommand(args []string) model.CommandResult {
	switch {
	case !c.up && args[0] == "queue":
		return ok("Failed to get the job queue for cluster 'lane-host'.\n  ClusterNotUpError: cluster lane-host is not up\n{}\n")
	case !c.up:
		return failed("ClusterNotUpError: cluster lane-host is not up")
	case c.queueDown && args[0] != "exec":
		return failed("ssh: connection to the head node refused")
	}

	return c.runQueueCommand(args)
}

// runQueueCommand answers the sky calls of the job queue of a cluster that is up.
func (c *fakeCluster) runQueueCommand(args []string) model.CommandResult {
	switch args[0] {
	case "exec":
		c.jobs = append(c.jobs, &fakeJob{name: args[4], command: args[6], status: "RUNNING", final: finalStatus(args[6])})

		return ok(fmt.Sprintf("Job submitted, ID: %d\n", len(c.jobs)))
	case "queue":
		return ok(c.queueText())
	case "cancel":
		if !slices.Contains(args, "-y") {
			return failed("Aborted!")
		}

		c.cancel(atoi(args[2]))

		return ok("")
	}

	return failed("sky: unknown command " + args[0])
}

// cancel stops the job with the number when it runs. A job that ended keeps its status.
func (c *fakeCluster) cancel(number int) {
	if number >= 1 && number <= len(c.jobs) && c.jobs[number-1].status == "RUNNING" {
		c.jobs[number-1].status = jobCancelStatus
	}
}

func atoi(text string) int {
	n, err := strconv.Atoi(text)
	if err != nil {
		return 0
	}

	return n
}

// queueText is the answer of `sky queue -o json`, newest job first. Reading the queue moves a running job one step.
func (c *fakeCluster) queueText() string {
	rows := make([]string, 0, len(c.jobs))

	for i, job := range c.jobs {
		if job.status == "RUNNING" {
			if job.reads++; job.reads >= 2 {
				job.status = job.final
			}
		}

		rows = append(rows, fmt.Sprintf(`{"job_id": %d, "job_name": %q, "status": %q, "log_path": "~/sky_logs/job-%d"}`, i+1, job.name, job.status, i+1))
	}

	slices.Reverse(rows) // the job table of SkyPilot 0.12.3.post1 orders by job id, newest first

	return fmt.Sprintf("{%q: [%s]}\n", clusterName, strings.Join(rows, ","))
}

// finalStatus is the status that the command gives its job. The command is the job script inside the sh -c word of the command line of the sky job.
func finalStatus(command string) string {
	script := scriptOf(command)

	switch {
	case strings.Contains(script, neverEnds):
		return "RUNNING"
	case strings.Contains(script, hosttest.UnknownCommand):
		return "WEIRD"
	case hosttest.Mangled(script), strings.Contains(script, hosttest.FailingCommand):
		return "FAILED"
	}

	return "SUCCEEDED"
}

// scriptOf cuts the word that follows sh -c out of the command line of a sky job and undoes its single quotes.
func scriptOf(command string) string {
	_, rest, _ := strings.Cut(command, " sh -c ")
	if !strings.HasPrefix(rest, "'") {
		return rest
	}

	return strings.ReplaceAll(rest[1:len(rest)-1], `'\''`, "'")
}

func (c *fakeCluster) runSSH(args []string) model.CommandResult {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.sshCalls = append(c.sshCalls, slices.Clone(args))

	at := 0
	for at+1 < len(args) && args[at] == "-o" {
		at += 2
	}

	words := args[at+1:] // the word at args[at] is the target

	switch {
	case !c.up:
		return model.CommandResult{ExitCode: sshDropped, Stderr: "ssh: Could not resolve hostname lane-host"}
	case c.mode == hosttest.Broken:
		return failed("ssh: broken")
	}

	return c.runHead(words)
}

// runHead is the head node: the commands that the host runs there.
func (c *fakeCluster) runHead(words []string) model.CommandResult {
	switch words[0] {
	case "test":
		return ok("")
	case "pwd":
		return ok(loginFolder + "\n")
	case "sh":
		return c.runShell(words)
	case "rm":
		c.draining = false

		return ok("")
	}

	return ok("")
}

// runShell is the head node running a shell script: the drain marker, the log tail, or any other script.
func (c *fakeCluster) runShell(words []string) model.CommandResult {
	if strings.Contains(words[2], "df -P") {
		if c.mode == hosttest.UnreadableDisk {
			return ok("no disk")
		}

		return ok(hosttest.DFBoth)
	}

	if strings.Contains(words[2], "touch") {
		c.draining = true

		return ok("")
	}

	if strings.Contains(words[2], "there()") && !c.draining {
		return model.CommandResult{ExitCode: 1}
	}

	if !strings.Contains(words[2], "tail -c") {
		return ok("-1\n")
	}

	if c.mode == hosttest.UnreadableLog {
		return failed("tail: cannot open the log")
	}

	return ok("the log of " + words[4] + "\n")
}

// newFakeHost returns a host over a fake cluster that is not up. The wait polls every millisecond.
func newFakeHost(t *testing.T, mode hosttest.Mode) (*Host, *fakeCluster) {
	t.Helper()

	c := newFakeCluster(mode)

	return newHostOver(t, c, c.sky()), c
}

// newHostOver returns a host that runs its sky commands on the runner sky, which is the fake cluster or a runner over it, and its ssh commands on the cluster.
func newHostOver(t *testing.T, c *fakeCluster, sky proc.Runner) *Host {
	t.Helper()

	config := model.HostConfig{Provider: Name, IdleMinutes: 60, MaxRun: 24 * time.Hour, LostAfter: 20 * time.Millisecond}

	var count atomic.Int64

	h, err := New(clusterName, config, sky, c.ssh(),
		WithClock(jobwait.Clock{Poll: time.Millisecond, Now: time.Now, Sleep: proc.Sleep}),
		WithNonce(func() string { return fmt.Sprintf("n%d", count.Add(1)) }))
	require.NoError(t, err)

	return h
}

func newConformingHost(t *testing.T, mode hosttest.Mode) host.Host {
	t.Helper()

	h, _ := newFakeHost(t, mode)

	return h
}

func TestHost_ConformsToHost(t *testing.T) {
	t.Parallel()

	hosttest.TestHost(t, newConformingHost)
}

func TestHost_ALostJobGivesNoProofWhileTheSkyQueueCannotBeReadAndTheProofOnceItCan(t *testing.T) {
	t.Parallel()

	h, c := newFakeHost(t, hosttest.Working)
	require.NoError(t, h.Up(t.Context()))

	id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: hosttest.PassingCommand})
	require.NoError(t, err)

	hosttest.CheckLostProof(t, h, hosttest.LostJob{
		ID:       id,
		LinkDown: func() { c.setQueueDown(true) },
		LinkUp:   func() { c.setQueueDown(false) },
		Proof:    model.LostEnded,
	})
}

func TestHost_DrainRefusesNewJobsAndResumeTakesThemAgain(t *testing.T) {
	t.Parallel()

	h, _ := newFakeHost(t, hosttest.Working)
	require.NoError(t, h.Up(t.Context()))

	hosttest.CheckDrain(t, h)
}
