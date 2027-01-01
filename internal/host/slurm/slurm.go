// Package slurm is the job half of the host contract for a Slurm cluster that beehest reaches over ssh.
// It runs sbatch, squeue, sacct, scancel, sinfo and scontrol on the head node through proc.Runner. It creates and deletes no machine:
// an adapter that owns a cluster, such as skypilot, builds a Queue over the ssh runner of that cluster and adds its own Up, Down and Status.
package slurm

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

var (
	errJobFields = errors.New("a job needs a name and a command")
	errWorkRoot  = errors.New("the head node gave a login folder that is not one absolute path")
)

const (
	drainReason   = "beehest"
	defaultPoll   = 10 * time.Second
	timeoutExit   = "124"       // the exit status of `timeout` for a command that it stopped
	canceledState = "CANCELLED" //nolint:misspell // Slurm's spelling
	lookback      = "7days"     // how far back sacct looks for the job of a key; it reads from midnight when it has no start time

	// stateFolder is the folder in the login folder of the head node that holds the lock files of the slot classes and the markers of the jobs that wait.
	stateFolder   = ".beehest"
	slotsFolder   = "slots"
	waitingPrefix = "waiting-"

	// waitingLine is the line that runningShell prints for a job that waits for a slot.
	waitingLine = "beehest-waiting"
	// runningShell prints waitingLine when the marker $1 exists, then the size of the log $2, or -1 for a log with no size.
	runningShell = `if test -e "$1"; then echo ` + waitingLine + `; fi
stat -c %s "$2" 2>/dev/null || echo -1`
)

// Slot is what the owner of the cluster does to keep the cluster busy while a job holds its work.
// Hold runs after the job is queued. Release runs when the work of the job is banked.
type Slot interface {
	Hold(ctx context.Context, job jobwait.Job) error
	Release(ctx context.Context, job jobwait.Job) error
}

// Queue is the Slurm queue on the head node of a cluster. The wait for a job is the jobwait engine over the Slurm reads.
type Queue struct {
	nonce  func() string
	link   *link.Link
	config model.HostConfig
	slot   Slot
	engine *jobwait.Engine
	limit  time.Duration // the run limit that sbatch gets; zero sends none
	asks   Resources     // the cores, memory and scratch disk that sbatch gets; an empty field sends no flag
	bank   func(ctx context.Context) error
	log    *slog.Logger // gets the warnings of the bank; nil writes none
}

// settings are the values that an Option replaces. The clock, the bank and the nonce are for tests.
type settings struct {
	clock jobwait.Clock
	// bank is the bank of the stop of the host, and jobBank the one at the end of a job that has no folder.
	bank, jobBank func(ctx context.Context) error

	nonce func() string
	limit time.Duration
	asks  Resources
	log   *slog.Logger
	// controlFolder makes the folder of the socket of the shared ssh connection. Nil turns the sharing off.
	controlFolder func() (string, error)
}

type Option func(*settings)

// WithControlFolder sets the function that makes the folder of the socket that the calls of the host share one ssh connection through. The host calls it only when it shares a connection: without it each call opens its own connection.
func WithControlFolder(folder func() (string, error)) Option {
	return func(s *settings) { s.controlFolder = folder }
}

// WithLogger sets the log that gets a warning when a commit goes away during a bank.
func WithLogger(log *slog.Logger) Option { return func(s *settings) { s.log = log } }

func WithClock(clock jobwait.Clock) Option { return func(s *settings) { s.clock = clock } }

// WithBank sets the bank of the work root, at the end of a job and at the stop of the host.
func WithBank(bank func(context.Context) error) Option {
	return func(s *settings) { s.bank, s.jobBank = bank, bank }
}

func WithNonce(nonce func() string) Option { return func(s *settings) { s.nonce = nonce } }

// WithLimit makes sbatch end every job at the run limit, with `--time`. Without it the queue sends no limit.
func WithLimit(limit time.Duration) Option { return func(s *settings) { s.limit = limit } }

// WithResources makes sbatch ask for the cores, the memory and the scratch disk, each as its own argument. An empty field sends no flag.
func WithResources(asks Resources) Option { return func(s *settings) { s.asks = asks } }

// controlFolderOf returns the function that the options set for the folder of the socket of the shared connection, which the link needs before the queue exists.
func controlFolderOf(opts []Option) func() (string, error) {
	var s settings

	for _, opt := range opts {
		opt(&s)
	}

	return s.controlFolder
}

// New returns the queue of the cluster that the link reaches.
func New(l *link.Link, config model.HostConfig, slot Slot, opts ...Option) *Queue {
	q := &Queue{link: l, config: config, slot: slot}
	s := settings{clock: jobwait.Clock{Poll: defaultPoll, Now: time.Now, Sleep: proc.Sleep}, bank: q.bankWork, jobBank: q.bankAfterJob, nonce: rand.Text}

	for _, opt := range opts {
		opt(&s)
	}

	q.nonce, q.limit, q.asks, q.bank, q.log = s.nonce, s.limit, s.asks, s.bank, s.log
	q.engine = jobwait.New(scheduler{l}, slot.Release, nil, s.clock, jobwait.ScopedBank(s.jobBank, q.bankFolder), time.Duration(config.StaleMinutes)*time.Minute, jobwait.Limits{LostAfter: config.LostAfter, StopLimit: config.StopLimit}, nil)

	return q
}

// Readings asks the head node whether Slurm drains and how much disk is free. The host is up.
func (q *Queue) Readings(ctx context.Context) (model.HostStatus, error) {
	draining, err := q.draining(ctx)
	if err != nil {
		return model.HostStatus{}, err
	}

	free, err := q.freeBytes(ctx)
	if err != nil {
		return model.HostStatus{}, err
	}

	state := model.HostUp
	if draining {
		state = model.HostDraining
	}

	return model.HostStatus{State: state, Disk: model.DiskReading{FreeBytes: free, Readable: true}}, nil
}

func (q *Queue) draining(ctx context.Context) (bool, error) {
	out, err := q.read(ctx, "sinfo", "sinfo", "-h", "-N", "-o", "%T")
	if err != nil {
		return false, err
	}

	return parseDraining(out)
}

// read runs a command on the head node. A dropped ssh link wraps link.ErrDropped, so a caller tells a head node that does not answer from a command that fails.
func (q *Queue) read(ctx context.Context, name string, words ...string) (string, error) {
	result := q.link.Exec(ctx, words...)
	if err := q.link.Drop(result); err != nil {
		return "", err
	}

	if result.ExitCode != 0 {
		return "", link.Failure(name, result)
	}

	return result.Stdout, nil
}

func (q *Queue) freeBytes(ctx context.Context) (uint64, error) {
	out, err := q.read(ctx, "df", "df", "-P", "-k", ".")
	if err != nil {
		return 0, err
	}

	return host.ParseFreeBytes(out)
}

// Submit queues the command in Slurm and returns the job id. Then it asks the slot to hold the cluster for the job.
// If the slot cannot hold, Submit cancels the Slurm job.
func (q *Queue) Submit(ctx context.Context, spec model.JobSpec) (model.JobID, error) {
	if spec.Name == "" || spec.Command == "" {
		return "", errJobFields
	}

	if err := errors.Join(spec.Slot.Check(), jobwait.CheckFolder(spec.Folder)); err != nil {
		return "", err
	}

	job, err := q.queue(ctx, spec)
	if err != nil {
		return "", err
	}

	if err = q.hold(ctx, job); err != nil {
		return "", err
	}

	return model.JobID(job.String()), nil
}

// queue runs sbatch and returns the handle of the new job, with a nonce made for this Submit.
// A spec with a Key names the job by the key and takes the digest of the key as the nonce, and it returns the job of that name when Slurm holds one.
func (q *Queue) queue(ctx context.Context, spec model.JobSpec) (jobwait.Job, error) {
	name, nonce := spec.Name, ""

	if spec.Key != "" {
		nonce = jobwait.KeyDigest(spec.Key)
		name += "-" + nonce

		found, err := q.named(ctx, name)
		if err != nil || found != "" {
			return jobwait.Job{ID: found, Nonce: nonce, Folder: spec.Folder}, err
		}
	} else {
		nonce = q.nonce()
	}

	return q.sbatch(ctx, spec, name, nonce)
}

// named returns the id of the job that Slurm holds under name: squeue for a job that the controller knows, then sacct for one that it forgot.
// A job that Slurm canceled does not count: it is the job that Submit canceled itself when the slot could not hold the cluster, and its retry starts a new one.
// It returns an empty id when neither holds such a job.
func (q *Queue) named(ctx context.Context, name string) (string, error) {
	for _, read := range [][]string{
		{"squeue", "-h", "--name=" + name, "-o", "%i|%T"},
		{"sacct", "-X", "-n", "-P", "-S", "now-" + lookback, "--name=" + name, "-o", "JobID,State"},
	} {
		result := q.link.Exec(ctx, read...)
		if err := q.link.Drop(result); err != nil {
			return "", err
		}

		if result.ExitCode != 0 {
			return "", link.Failure(read[0], result)
		}

		if id := firstKept(result.Stdout); id != "" {
			return parseSubmitted(id)
		}
	}

	return "", nil
}

// firstKept returns the job id of the first `id|state` line whose state is not a cancel, or an empty text.
func firstKept(out string) string {
	for _, line := range model.NonEmptyLines(out) {
		id, state, _ := strings.Cut(line, "|")
		if !strings.HasPrefix(state, canceledState) {
			return id
		}
	}

	return ""
}

// sbatchFlags returns the words of the sbatch command before the wrapped command: the name, the run limit and the resources.
func (q *Queue) sbatchFlags(name string) []string {
	words := []string{"sbatch", "--parsable", "--job-name=" + name}
	if q.limit > 0 {
		words = append(words, "--time="+strconv.FormatInt(int64(math.Ceil(q.limit.Minutes())), 10))
	}

	return append(words, q.asks.flags()...)
}

// sbatch submits the job and returns its handle.
func (q *Queue) sbatch(ctx context.Context, spec model.JobSpec, name, nonce string) (jobwait.Job, error) {
	words := q.sbatchFlags(name)

	marker := `"` + path.Join(stateFolder, waitingPrefix) + `$SLURM_JOB_ID"`
	command := host.SlotWrap(spec.Slot, model.ShellQuote(path.Join(stateFolder, slotsFolder, spec.Slot.Class)), marker, spec.Command)

	out, err := q.link.Remote(ctx, "sbatch", append(words, "--wrap="+command)...)
	if err != nil {
		return jobwait.Job{}, err
	}

	id, err := parseSubmitted(out)
	if err != nil {
		return jobwait.Job{}, err
	}

	return jobwait.Job{ID: id, Nonce: nonce, Folder: spec.Folder}, nil
}

// hold asks the slot to hold the cluster. If it cannot, the Slurm job is canceled.
func (q *Queue) hold(ctx context.Context, job jobwait.Job) error {
	err := q.slot.Hold(ctx, job)
	if err == nil {
		return nil
	}

	if _, cancelErr := q.link.Remote(ctx, "scancel", "scancel", job.ID); cancelErr != nil {
		err = errors.Join(err, cancelErr)
	}

	return err
}

// Wait polls Slurm until the job has a final state. It reads squeue while the controller knows the job and sacct afterwards.
// A state that beehest does not know is an error, never a guess.
//
// A job holds its slot until its work is banked, for at most max_run. Wait banks the work in every repository under the work root
// (WorkRoot, to host.private_remote), then releases the slot of the job. A host with no repository has nothing to bank.
// Work that cannot be banked is an error, and Wait returns the state of the job together with that error.
// The job id holds the Slurm job id and the nonce of the slot, so any handle can wait for a job it is given, also after a restart.
// Wait refuses an id that Submit did not return.
func (q *Queue) Wait(ctx context.Context, id model.JobID) (model.JobState, error) {
	job, err := parseJobID(id)
	if err != nil {
		return model.JobUnknown, err
	}

	return q.engine.Wait(ctx, job)
}

// Cancel stops the job, waits until Slurm reports it final, banks the work of the host and releases the slot, as Wait does.
// scancel only signals the job, so the bank waits for the job to stop writing. When scancel fails, the job may still run,
// so the slot keeps the cluster busy (at most max_run) and Cancel returns the error.
// Any handle can cancel a job it is given: the job id holds the nonce of the slot. Cancel refuses an id that Submit did not return.
func (q *Queue) Cancel(ctx context.Context, id model.JobID) error {
	job, err := parseJobID(id)
	if err != nil {
		return err
	}

	return q.engine.Cancel(ctx, job)
}

// LostProof runs scancel and then reads the state of the job. A final state that the scheduler named (succeeded, failed, canceled or timed out) is the proof
// that the job no longer runs. A state that is not final, a read that fails and a link that is down are no proof, and the note says which.
// The result of scancel is not read: it fails for a job that already ended, and the state read owns that fact.
// An empty record (died) is no proof either: the accounting record can come late. The result says so in NoRecord.
// A controller that lost its state counts its job numbers from the start again, so a number can belong to another job by now. LostProof cancels no such job, and says NoRecord.
func (q *Queue) LostProof(ctx context.Context, id model.JobID) (model.LostProof, error) {
	job, err := parseJobID(id)
	if err != nil {
		return model.LostProof{}, err
	}

	owned, err := q.owns(ctx, job)

	switch {
	case err != nil:
		return unreadable(job, err), nil
	case !owned:
		return model.LostProof{NoRecord: true, Note: fmt.Sprintf("job %s: another job has its number now, and Slurm holds no record of this one", job)}, nil
	}

	q.link.Exec(ctx, "scancel", job.ID)

	return q.stateProof(ctx, job), nil
}

// unreadable is the answer for a job whose record the scheduler did not give.
func unreadable(job jobwait.Job, err error) model.LostProof {
	return model.LostProof{Note: fmt.Sprintf("job %s: the state cannot be read, so it may still run (%v)", job, err)}
}

// owns reports whether the number of the job is still the number of this job. A keyed Submit names its job by the nonce, so the name says it.
// A job with no key has nothing to compare, and a number that Slurm has no record of belongs to no other job.
func (q *Queue) owns(ctx context.Context, job jobwait.Job) (bool, error) {
	if !keyedNonce.MatchString(job.Nonce) {
		return true, nil
	}

	name, err := q.nameOf(ctx, job.ID)

	return name == "" || strings.HasSuffix(name, "-"+job.Nonce), err
}

// nameOf reads the name of the job with this number: from squeue while the controller knows the job, and from sacct afterwards. It is empty when neither holds the number.
func (q *Queue) nameOf(ctx context.Context, id string) (string, error) {
	result := q.link.Exec(ctx, "squeue", "-h", "-j", id, "-o", "%j")
	if err := q.link.Drop(result); err != nil {
		return "", err
	}

	if name := strings.TrimSpace(result.Stdout); result.ExitCode == 0 && name != "" {
		return name, nil
	}

	out, err := q.read(ctx, "sacct", "sacct", "-X", "-n", "-P", "-j", id, "-o", "JobName")

	return strings.TrimSpace(out), err
}

// stateProof reads the state of the job after its cancel.
func (q *Queue) stateProof(ctx context.Context, job jobwait.Job) model.LostProof {
	state, err := scheduler{q.link}.state(ctx, job)

	switch {
	case err != nil:
		return unreadable(job, err)
	case ended(state):
		return model.LostProof{Kind: model.LostEnded, Note: fmt.Sprintf("job %s: Slurm reads the state %s", job, state)}
	case state == model.JobDied:
		return model.LostProof{NoRecord: true, Note: fmt.Sprintf("job %s: Slurm holds no record of the job yet, and the accounting record can come late", job)}
	}

	return model.LostProof{Note: fmt.Sprintf("job %s: Slurm reads the state %s, so it may still run", job, state)}
}

// ended reports whether the state is one that Slurm names for a job that no longer runs. The empty record (died) is not.
func ended(state model.JobState) bool {
	return state == model.JobSucceeded || state == model.JobFailed || state == model.JobCanceled || state == model.JobTimedOut
}

type scheduler struct{ link *link.Link }

// Observe reads the state, and the waiting marker and the size of the log only for a running job. A running job that waits for a slot of its class reads pending.
func (s scheduler) Observe(ctx context.Context, job jobwait.Job) (model.JobState, int64, error) {
	state, err := s.state(ctx, job)
	if err != nil || state != model.JobRunning {
		return state, -1, err
	}

	waiting, size, err := s.running(ctx, job)
	if waiting {
		return model.JobPending, -1, nil
	}

	return state, size, err
}

// state reads squeue while the controller knows the job and sacct afterwards.
func (s scheduler) state(ctx context.Context, job jobwait.Job) (model.JobState, error) {
	result := s.link.Exec(ctx, "squeue", "-h", "-j", job.ID, "-o", "%T")
	if err := s.link.Drop(result); err != nil {
		return model.JobUnknown, err
	}

	if result.ExitCode == 0 && strings.TrimSpace(result.Stdout) != "" {
		return parseJobState(result.Stdout)
	}

	return s.recorded(ctx, job.ID)
}

// recorded reads the state of a job from sacct, which keeps it after the controller forgets the job.
func (s scheduler) recorded(ctx context.Context, id string) (model.JobState, error) {
	result := s.link.Exec(ctx, "sacct", "-X", "-n", "-P", "-j", id, "-o", "State,ExitCode")
	if err := s.link.Drop(result); err != nil {
		return model.JobUnknown, err
	}

	switch {
	case result.ExitCode != 0:
		return model.JobUnknown, link.Failure("sacct", result)
	case strings.TrimSpace(result.Stdout) == "":
		// Neither squeue nor sacct holds the job: nothing runs it and no result exists.
		return model.JobDied, nil
	}

	return parseJobState(result.Stdout)
}

// running reads in one remote command whether the job waits for a slot of its class and the size of its log.
// A read that fails reads as no marker and a size of -1, which counts as no growth; only a dropped link is an error.
func (s scheduler) running(ctx context.Context, job jobwait.Job) (bool, int64, error) {
	result := s.link.Exec(ctx, "sh", "-c", runningShell, "sh", path.Join(stateFolder, waitingPrefix+job.ID), "slurm-"+job.ID+".out")
	if err := s.link.Drop(result); err != nil {
		return false, -1, err
	}

	lines := model.NonEmptyLines(result.Stdout)
	if result.ExitCode != 0 || len(lines) == 0 {
		return false, -1, nil
	}

	size, err := strconv.ParseInt(lines[len(lines)-1], 10, 64)
	if err != nil {
		size = -1
	}

	return slices.Contains(lines, waitingLine), size, nil
}

func (s scheduler) Stop(ctx context.Context, job jobwait.Job) error {
	_, err := s.link.Remote(ctx, "scancel", "scancel", job.ID)

	return err
}

// LostAdvice is what a person does about a job whose wait ended as lost. The job may still run, so a second run needs a cancel of the first one.
func (scheduler) LostAdvice(job jobwait.Job) string {
	return fmt.Sprintf("job %s may still run on the host. Check it with `squeue` on the host and cancel it there with `scancel` and the job number (the digits before the dash in the job id). Run it again only after the cancel", job)
}

func (scheduler) StuckAdvice(job jobwait.Job) string {
	return fmt.Sprintf("Check it with `squeue` on the host and cancel it again with `scancel %s`", job.ID)
}

// WorkRoot is the absolute path of the login folder of the head node. Wait and host.Teardown scan it for repositories.
func (q *Queue) WorkRoot(ctx context.Context) (string, error) {
	out, err := q.link.Remote(ctx, "pwd", "pwd", "-P")
	if err != nil {
		return "", err
	}

	lines := model.NonEmptyLines(out)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "/") {
		return "", fmt.Errorf("%w: %q", errWorkRoot, model.FirstLine(out))
	}

	return lines[0], nil
}

// bankWork banks the work of the head node before the host stops. git and find run on the head node through ssh, from the work root.
func (q *Queue) bankWork(ctx context.Context) error {
	return q.onRoot(ctx, func(root string) error {
		return host.BankAll(ctx, q.link.Runner("git"), q.link.Runner("find"), root, q.config.PrivateRemote, host.WithRepoBudget(q.config.BankBudget))
	})
}

// bankAfterJob banks the work of the head node at the end of a job that has no folder. The folders of jobs that run are left out.
func (q *Queue) bankAfterJob(ctx context.Context) error {
	return q.onRoot(ctx, func(root string) error {
		return host.BankAfterJob(ctx, q.link.Runner("git"), q.link.Runner("find"), q.link.Runner("sh"), root, q.config.PrivateRemote, host.WithRepoBudget(q.config.BankBudget), q.lostWarnings())
	})
}

// onRoot runs bank with the work root of the head node.
func (q *Queue) onRoot(ctx context.Context, bank func(root string) error) error {
	root, err := q.WorkRoot(ctx)
	if err != nil {
		return err
	}

	return bank(root)
}

// bankFolder banks the work in one folder of the head node, the folder of a job. A folder that is gone holds no work.
func (q *Queue) bankFolder(ctx context.Context, folder string) error {
	return host.BankFolder(ctx, q.link.Runner("git"), q.link.Runner("find"), q.link.Runner("test"), folder, q.config.PrivateRemote, host.WithRepoBudget(q.config.BankBudget), q.lostWarnings())
}

// lostWarnings sends the warning for a commit that goes away during the bank to the log of the queue.
func (q *Queue) lostWarnings() host.ScanOption {
	return host.WithLostWarnings(q.link.Runner("sh"), q.log)
}

// logTailBytes is the most bytes that Log reads from the end of the log of a job.
const logTailBytes = 16384

// Log returns the end of the log of a job: at most logTailBytes bytes of it, as model.LogEnd gives them.
func (q *Queue) Log(ctx context.Context, id model.JobID) (string, error) {
	job, err := parseJobID(id)
	if err != nil {
		return "", err
	}

	read, err := q.link.Remote(ctx, "tail", "tail", "-c", strconv.Itoa(logTailBytes), logName(job.ID))

	return model.LogEnd(read, logTailBytes), err
}

// LogPath returns the path of the log of a job: Slurm writes it in the login folder, which is the work root.
func (q *Queue) LogPath(ctx context.Context, id model.JobID) (string, error) {
	job, err := parseJobID(id)
	if err != nil {
		return "", err
	}

	root, err := q.WorkRoot(ctx)
	if err != nil {
		return "", err
	}

	return path.Join(root, logName(job.ID)), nil
}

// logName is the name of the file that Slurm writes the output of a job to.
func logName(job string) string { return "slurm-" + job + ".out" }

// Drain makes every node refuse new jobs. Running jobs finish. Each node shows one fixed reason, so the note is not used.
func (q *Queue) Drain(ctx context.Context, _ model.DrainNote) error {
	return q.setNodes(ctx, "DRAIN", "Reason="+drainReason)
}

// Resume makes every node take jobs again.
func (q *Queue) Resume(ctx context.Context) error {
	return q.setNodes(ctx, "RESUME")
}

func (q *Queue) setNodes(ctx context.Context, state string, extra ...string) error {
	out, err := q.link.Remote(ctx, "sinfo", "sinfo", "-h", "-N", "-o", "%N")
	if err != nil {
		return err
	}

	nodes, err := parseNodes(out)
	if err != nil {
		return err
	}

	for _, node := range nodes {
		words := append([]string{"scontrol", "update", "NodeName=" + node, "State=" + state}, extra...)
		if _, err = q.link.Remote(ctx, "scontrol", words...); err != nil {
			return err
		}
	}

	return nil
}

// flags returns the sbatch argument of each field that is set.
func (r Resources) flags() []string {
	var words []string

	if r.CPUs > 0 {
		words = append(words, "--cpus-per-task="+strconv.Itoa(r.CPUs))
	}

	if r.Memory != "" {
		words = append(words, "--mem="+r.Memory)
	}

	if r.Scratch != "" {
		words = append(words, "--tmp="+r.Scratch)
	}

	return words
}
