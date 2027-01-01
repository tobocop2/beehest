package skypilot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
)

var (
	errJobFields = errors.New("a job needs a name and a command")
	errDraining  = errors.New("the host is draining and takes no new job. Resume the host, or use another host")
	errNotQueued = errors.New("sky exec returned, but the sky queue holds no job of that name")
	errWorkRoot  = errors.New("the head node gave a login folder that is not one absolute path")
	// errLaunchChanged is the refusal of a Submit whose cluster was replaced while the job was placed: the job number could belong to the old or to the new cluster.
	errLaunchChanged = errors.New("the cluster was replaced while the job was placed")
	errNoLogPath     = errors.New("the sky queue lists no log for the job")
)

const (
	// cancelCommand is the sky command that stops a job.
	cancelCommand = "cancel"

	// stateFolder is the folder in the login folder of the head node that holds the lock files of the slot classes, the markers of the jobs that wait and the drain marker.
	stateFolder   = ".beehest"
	slotsFolder   = "slots"
	waitingPrefix = "waiting-"
	drainMarker   = stateFolder + "/draining"

	// killAfterSeconds is the time that the run limit gives a job to end on the stop signal before it gets the kill signal.
	killAfterSeconds = 30

	// waitingLine is the line that runningShell prints for a job that waits for a slot.
	waitingLine = "beehest-waiting"
	// runningShell prints waitingLine when the marker $1 exists, then the size of the log $2, or -1 for a log with no size.
	// The log of a sky job is a file, or a folder with the file run.log in it. A path that starts with ~/ is in the login folder.
	runningShell = `if test -e "$1"; then echo ` + waitingLine + `; fi
p=$2
` + logFileShell + `
stat -c %s "$p" 2>/dev/null || echo -1`

	// logFileShell turns the log path p of a sky job into the log file.
	logFileShell = `case "$p" in "~/"*) p="$HOME/${p#"~/"}" ;; esac
if test -d "$p"; then p="$p/run.log"; fi`

	// logTailBytes is the most bytes that Log reads from the end of the log of a job, as the other host adapters do.
	logTailBytes = 16384

	// tailShell prints the last $2 bytes of the log file of the sky job with the log path $1.
	tailShell = `p=$1
` + logFileShell + `
tail -c "$2" "$p"`
)

// nameChars is every character that a sky job name cannot hold.
var nameChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// jobs reads the job queue of the cluster. A cluster that the answer has no key for gives a read with no answer: an error that wraps link.ErrDropped.
func (h *Host) jobs(ctx context.Context) ([]queueRecord, error) {
	out, err := link.Run(ctx, h.sky, "sky queue", []string{"queue", "-o", jsonFormat, h.cluster})
	if err != nil {
		return nil, err
	}

	answer, err := decodeQueue(out)
	if err != nil {
		return nil, err
	}

	records, listed := answer[h.cluster]
	if !listed {
		return nil, fmt.Errorf("%w: sky queue lists no jobs for cluster %s: %q", link.ErrDropped, h.cluster, model.FirstLine(out))
	}

	return records, nil
}

// named returns the number of the job that the queue holds under name, or an empty text when it holds none.
// Two live jobs of one name are a duplicate start of one key: the lowest number is the job of the key, and named cancels every other one. A retry that finds a copy left by a failed cancel cancels it again.
func (h *Host) named(ctx context.Context, name string) (string, error) {
	numbers, err := h.liveNumbers(ctx, name)
	if err != nil || len(numbers) == 0 {
		return "", err
	}

	for _, younger := range numbers[1:] {
		if _, err := link.Run(ctx, h.sky, "sky cancel", []string{cancelCommand, h.cluster, strconv.FormatInt(younger, 10), "-y"}); err != nil {
			return "", err
		}
	}

	return strconv.FormatInt(numbers[0], 10), nil
}

// liveNumbers returns the numbers of the jobs that the queue holds under name and that were not canceled, the lowest first.
func (h *Host) liveNumbers(ctx context.Context, name string) ([]int64, error) {
	records, err := h.jobs(ctx)
	if err != nil {
		return nil, err
	}

	numbers, err := liveIn(records, name)
	slices.Sort(numbers)

	return numbers, err
}

// liveIn returns the numbers of the records that are live jobs of the name.
func liveIn(records []queueRecord, name string) ([]int64, error) {
	var numbers []int64

	for _, record := range records {
		live, err := liveNamed(record, name)
		if err != nil {
			return nil, err
		}

		if live {
			numbers = append(numbers, *record.JobID)
		}
	}

	return numbers, nil
}

// liveNamed reports whether the record is a job of the name that was not canceled. A canceled job is the job of an earlier try, and its retry starts a new one.
// A status that cannot be read is an error: the job may be the one that is wanted.
func liveNamed(record queueRecord, name string) (bool, error) {
	if *record.Name != name {
		return false, nil
	}

	state, err := queueState(*record.Status)

	return state != model.JobCanceled, err
}

// jobState reads the state of the job with the number, and the path of its log. A number that the queue does not list reads as died.
func (h *Host) jobState(ctx context.Context, number string) (model.JobState, string, error) {
	record, listed, err := h.record(ctx, number)
	if err != nil {
		return model.JobUnknown, "", err
	}

	if !listed {
		return model.JobDied, "", nil
	}

	state, err := queueState(*record.Status)

	return state, record.LogPath, err
}

// record reads the queue and returns the record of the job with the number, and whether the queue lists it.
func (h *Host) record(ctx context.Context, number string) (queueRecord, bool, error) {
	records, err := h.jobs(ctx)
	if err != nil {
		return queueRecord{}, false, err
	}

	at := slices.IndexFunc(records, func(record queueRecord) bool { return strconv.FormatInt(*record.JobID, 10) == number })
	if at < 0 {
		return queueRecord{}, false, nil
	}

	return records[at], true, nil
}

// errNoCluster is the answer of sky for a cluster that it does not list.
var errNoCluster = errors.New("sky lists no cluster of that name")

// errClusterHash is the refusal of a cluster record with no usable launch hash.
var errClusterHash = errors.New("sky status gave no usable cluster_hash for the cluster")

// launchHash reads the cluster_hash of the cluster: the identity of one launch of it. A cluster that comes back under the same name has a new hash.
func (h *Host) launchHash(ctx context.Context) (string, error) {
	out, err := h.skyStatus(ctx)
	if err != nil {
		return "", err
	}

	records, err := decodeClusters(out)
	if err != nil {
		return "", err
	}

	return h.hashIn(records)
}

// hashIn returns the launch hash of the record of the cluster. The hash goes into the job id, so it must be a plain word.
func (h *Host) hashIn(records []clusterRecord) (string, error) {
	for _, record := range records {
		if *record.Name != h.cluster {
			continue
		}

		if !wordPattern.MatchString(record.Hash) {
			return "", fmt.Errorf("%w: cluster %s", errClusterHash, h.cluster)
		}

		return record.Hash, nil
	}

	return "", fmt.Errorf("%w: %s", errNoCluster, h.cluster)
}

// sameLaunch is nil when the cluster is the one that the job id names. A cluster that is gone, or one that came back under the same name, gives an error that wraps host.ErrLost:
// the job ended with the first cluster, and its number on the new one is the job of another run.
func (h *Host) sameLaunch(ctx context.Context, hash string) error {
	now, err := h.launchHash(ctx)

	switch {
	case errors.Is(err, errNoCluster):
		return fmt.Errorf("%w: %w", host.ErrLost, err)
	case err != nil:
		return err
	case now != hash:
		return fmt.Errorf("%w: cluster %s came back with another launch, so the job ended with the first one", host.ErrLost, h.cluster)
	}

	return nil
}

// Submit runs the command as one job in the sky queue of the cluster and returns the job id. The id holds the launch hash of the cluster.
// A spec with a Key names the job by the digest of the key and returns the job of that name when the queue holds one.
// The command ends at `host.max_run`: sky has no run limit of its own, so the job runs under timeout.
func (h *Host) Submit(ctx context.Context, spec model.JobSpec) (model.JobID, error) {
	if err := checkSpec(spec); err != nil {
		return "", err
	}

	hash, err := h.admit(ctx)
	if err != nil {
		return "", err
	}

	name, nonce := nameAndNonce(spec, h.nonce)

	number, err := h.numberOn(ctx, hash, spec, name, nonce)
	if err != nil {
		return "", err
	}

	return model.JobID(jobwait.Job{ID: hash + ":" + number, Nonce: nonce, Folder: spec.Folder}.String()), nil
}

// numberOn returns the number of the job of the spec, and refuses it when the cluster that holds it is not the one of the hash.
func (h *Host) numberOn(ctx context.Context, hash string, spec model.JobSpec, name, nonce string) (string, error) {
	number, err := h.numberOf(ctx, spec, name, nonce)
	if err != nil {
		return "", err
	}

	return number, h.placedOn(ctx, hash, name)
}

// placedOn is nil when the cluster still has the launch hash that Submit read first. The hash is read again after the job number,
// so the job is on that cluster only when both reads agree. A cluster that was replaced in between is an error, and its job is never named by the old hash.
func (h *Host) placedOn(ctx context.Context, hash, name string) error {
	err := h.sameLaunch(ctx, hash)
	if errors.Is(err, host.ErrLost) {
		return fmt.Errorf("%w: cluster %s, job %s", errLaunchChanged, h.cluster, name)
	}

	return err
}

// admit returns the launch hash of the cluster when the cluster takes a new job: it is listed, and its host does not drain.
func (h *Host) admit(ctx context.Context) (string, error) {
	hash, err := h.launchHash(ctx)
	if err != nil {
		return "", err
	}

	draining, err := h.draining(ctx)

	return hash, cmp.Or(err, boolError(draining, errDraining))
}

// checkSpec refuses a job that Submit cannot place: no name or command, a slot that is not valid, or a folder that is not an absolute path.
func checkSpec(spec model.JobSpec) error {
	if spec.Name == "" || spec.Command == "" {
		return errJobFields
	}

	return errors.Join(spec.Slot.Check(), jobwait.CheckFolder(spec.Folder))
}

// boolError is err when refused is true, and nil otherwise.
func boolError(refused bool, err error) error {
	if refused {
		return err
	}

	return nil
}

// numberOf returns the number of the job of the spec: the one that the queue holds for its key, or the one that a new `sky exec` starts.
func (h *Host) numberOf(ctx context.Context, spec model.JobSpec, name, nonce string) (string, error) {
	number, err := h.existing(ctx, spec.Key, name)
	if err != nil || number != "" {
		return number, err
	}

	return h.start(ctx, name, h.command(spec, nonce))
}

// existing returns the number of the job that a keyed Submit already started, or an empty text. A Submit with no key starts a new job each time.
func (h *Host) existing(ctx context.Context, key, name string) (string, error) {
	if key == "" {
		return "", nil
	}

	return h.named(ctx, name)
}

// start runs `sky exec` for the command and reads the number of the new job from the queue by its name.
// Two submitters of one key can both start a job: named keeps the job with the lowest number and cancels the others, so one job is left.
func (h *Host) start(ctx context.Context, name, command string) (string, error) {
	if _, err := link.Run(ctx, h.sky, "sky exec", []string{"exec", h.cluster, "-d", "-n", name, "--", command}); err != nil {
		return "", err
	}

	number, err := h.named(ctx, name)
	if err != nil || number == "" {
		return "", cmp.Or(err, fmt.Errorf("%w: %s", errNotQueued, name))
	}

	return number, nil
}

// nameAndNonce returns the name of the sky job and the nonce in it. A keyed spec takes the digest of the key as the nonce, so the same key gets the same name.
func nameAndNonce(spec model.JobSpec, fresh func() string) (name, nonce string) {
	nonce = jobwait.KeyDigest(spec.Key)
	if spec.Key == "" {
		nonce = fresh()
	}

	return nameChars.ReplaceAllString(spec.Name, "-") + "-" + nonce, nonce
}

// command is the command line of the sky job: the login folder, the run limit, and the job script, which waits for a slot of its class when the spec has one.
func (h *Host) command(spec model.JobSpec, nonce string) string {
	folder := model.ShellQuote(path.Join(stateFolder, slotsFolder, spec.Slot.Class))
	marker := model.ShellQuote(path.Join(stateFolder, waitingPrefix+nonce))
	script := host.SlotWrap(spec.Slot, folder, marker, spec.Command)

	return fmt.Sprintf("cd ~ && timeout -k %d %d sh -c %s", killAfterSeconds, h.config.RunLimitSeconds(), model.ShellQuote(script))
}

// Wait polls the sky queue until the job has a final state, then banks the work of the host. A state that beehest does not know is an error, never a guess.
// A job that hits `host.max_run` reads as failed: the sky queue has no timed-out state. Wait refuses an id that Submit did not return.
func (h *Host) Wait(ctx context.Context, id model.JobID) (model.JobState, error) {
	job, err := parseJobID(id)
	if err != nil {
		return model.JobUnknown, err
	}

	return h.engine.Wait(ctx, job)
}

// Cancel stops the job with `sky cancel`, waits until the queue reports it final, and banks the work of the host.
// It cancels only when the cluster is the one that the job id names. Cancel refuses an id that Submit did not return.
func (h *Host) Cancel(ctx context.Context, id model.JobID) error {
	job, err := parseJobID(id)
	if err != nil {
		return err
	}

	return h.engine.Cancel(ctx, job)
}

// scheduler is the sky job queue as the jobwait engine reads it.
type scheduler struct{ h *Host }

// Observe reads the state of the job, and the waiting marker and the size of the log only for a job that runs. A job that waits for a slot of its class reads pending.
// The queue is read before the launch hash, so a cluster that came back between the two reads is seen and its job numbers are never taken for the job.
func (s scheduler) Observe(ctx context.Context, job jobwait.Job) (model.JobState, int64, error) {
	hash, number := launchAndNumber(job)

	state, logPath, err := s.h.jobState(ctx, number)
	if err == nil {
		err = droppedFor(s.h.sameLaunch(ctx, hash))
	}

	if err != nil {
		return model.JobUnknown, -1, err
	}

	if state != model.JobRunning {
		return state, -1, nil
	}

	return s.h.running(ctx, job.Nonce, logPath)
}

// droppedFor turns the loss of the cluster into a read with no answer, which the wait turns into lost after host.lost_after. Any other error stays.
func droppedFor(err error) error {
	if errors.Is(err, host.ErrLost) {
		return fmt.Errorf("%w: %w", link.ErrDropped, err)
	}

	return err
}

// Stop runs `sky cancel` for the job, when the cluster is the one that the job id names.
func (s scheduler) Stop(ctx context.Context, job jobwait.Job) error {
	hash, number := launchAndNumber(job)

	if err := s.h.sameLaunch(ctx, hash); err != nil {
		return err
	}

	_, err := link.Run(ctx, s.h.sky, "sky cancel", []string{cancelCommand, s.h.cluster, number, "-y"})

	return err
}

// LostAdvice is what a person does about a job whose wait ended as lost. The job may still run, so a second run needs a cancel of the first one.
func (scheduler) LostAdvice(job jobwait.Job) string {
	return fmt.Sprintf("job %s may still run on the host. Check it with `sky queue` for the cluster and cancel it there with `sky cancel` and the job number. Run it again only after the cancel", job)
}

func (s scheduler) StuckAdvice(job jobwait.Job) string {
	_, number := launchAndNumber(job)

	return fmt.Sprintf("Check it with `sky queue %s` and cancel it again with `sky cancel %s %s`", s.h.cluster, s.h.cluster, number)
}

// running reads in one remote command whether the job waits for a slot of its class and the size of its log. A job that waits reads pending, and any other reads running.
// A read that fails reads as no marker and a size of -1, which counts as no growth; only a dropped link is an error.
func (h *Host) running(ctx context.Context, nonce, logPath string) (model.JobState, int64, error) {
	result := h.link.Exec(ctx, "sh", "-c", runningShell, "sh", path.Join(stateFolder, waitingPrefix+nonce), logPath)
	if err := h.link.Drop(result); err != nil {
		return model.JobRunning, -1, err
	}

	lines := model.NonEmptyLines(result.Stdout)
	if result.ExitCode != 0 || len(lines) == 0 {
		return model.JobRunning, -1, nil
	}

	if slices.Contains(lines, waitingLine) {
		return model.JobPending, -1, nil
	}

	size, err := strconv.ParseInt(lines[len(lines)-1], 10, 64)
	if err != nil {
		size = -1
	}

	return model.JobRunning, size, nil
}

// LostProof reads the cluster with `sky status -r`, named, before it asks the queue. An empty answer to the named call is the proof that the job no longer runs (LostGone),
// and so is a cluster of the same name with another launch hash than the job id holds. On the same cluster the proof comes from the queue: LostProof runs `sky cancel` and reads the state of the job.
// A final state is the proof that the job no longer runs. A call that fails, an answer that is not recognized, an answer that lists other clusters and not this one,
// a cluster that is not up (starting or stopped) and a state that is not final are no proof, and the note says which.
func (h *Host) LostProof(ctx context.Context, id model.JobID) (model.LostProof, error) {
	job, err := parseJobID(id)
	if err != nil {
		return model.LostProof{}, err
	}

	hash, number := launchAndNumber(job)

	launch, proof, ask := h.clusterProof(ctx, id)
	switch {
	case !ask:
		return proof, nil
	case launch != hash:
		return model.LostProof{Kind: model.LostGone, Note: fmt.Sprintf("cluster %s: it came back with another launch, so job %s ended with the first one", h.cluster, id)}, nil
	}

	return h.queueProof(ctx, id, number), nil
}

// queueProof runs `sky cancel` and then reads the state of the job. The result of the cancel is not read: it does nothing for a job that already ended, and the state read owns that fact.
func (h *Host) queueProof(ctx context.Context, id model.JobID, number string) model.LostProof {
	h.sky.Run(ctx, []string{cancelCommand, h.cluster, number, "-y"})

	state, _, err := h.jobState(ctx, number)

	switch {
	case err != nil:
		return h.unproven(id, "the state cannot be read", err)
	case ended(state):
		return model.LostProof{Kind: model.LostEnded, Note: fmt.Sprintf("job %s: the sky queue reads the state %s", id, state)}
	case state == model.JobDied:
		proof := h.unproven(id, "the sky queue holds no record of the job", nil)
		proof.NoRecord = true

		return proof
	}

	return h.unproven(id, "the sky queue reads the state "+string(state), nil)
}

// WorkRoot is the absolute path of the login folder of the head node. Wait and host.Teardown scan it for repositories.
func (h *Host) WorkRoot(ctx context.Context) (string, error) {
	out, err := h.link.Remote(ctx, "pwd", "pwd", "-P")
	if err != nil {
		return "", err
	}

	lines := model.NonEmptyLines(out)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "/") {
		return "", fmt.Errorf("%w: %q", errWorkRoot, model.FirstLine(out))
	}

	return lines[0], nil
}

// bankAfterJob banks the work of the head node at the end of a job that has no folder. The folders of jobs that run are left out. git, find and sh run on the head node through ssh, from the work root.
func (h *Host) bankAfterJob(ctx context.Context) error {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return err
	}

	return host.BankAfterJob(ctx, h.link.Runner("git"), h.link.Runner("find"), h.link.Runner("sh"), root, h.config.PrivateRemote, host.WithRepoBudget(h.config.BankBudget), h.lostWarnings())
}

// bankFolder banks the work in one folder of the head node, the folder of a job. A folder that is gone holds no work.
func (h *Host) bankFolder(ctx context.Context, folder string) error {
	return host.BankFolder(ctx, h.link.Runner("git"), h.link.Runner("find"), h.link.Runner("test"), folder, h.config.PrivateRemote, host.WithRepoBudget(h.config.BankBudget), h.lostWarnings())
}

// lostWarnings sends the warning for a commit that goes away during the bank to the log of the host.
func (h *Host) lostWarnings() host.ScanOption {
	return host.WithLostWarnings(h.link.Runner("sh"), h.log)
}

// Log returns the end of the log of a job: at most logTailBytes bytes of it, as model.LogEnd gives them. It reads only a job of the cluster that the job id names.
func (h *Host) Log(ctx context.Context, id model.JobID) (string, error) {
	job, err := parseJobID(id)
	if err != nil {
		return "", err
	}

	path, err := h.logPath(ctx, job)
	if err != nil {
		return "", err
	}

	read, err := h.link.Remote(ctx, "tail", "sh", "-c", tailShell, "sh", path, strconv.Itoa(logTailBytes))

	return model.LogEnd(read, logTailBytes), err
}

// LogPath returns the path of the log of a job on the head node.
func (h *Host) LogPath(ctx context.Context, id model.JobID) (string, error) {
	job, err := parseJobID(id)
	if err != nil {
		return "", err
	}

	return h.logPath(ctx, job)
}

// logPath returns the path of the log of a job on the head node, from the sky queue.
func (h *Host) logPath(ctx context.Context, job jobwait.Job) (string, error) {
	record, listed, err := h.launchRecord(ctx, job)
	if err != nil {
		return "", err
	}

	if !listed || record.LogPath == "" {
		_, number := launchAndNumber(job)

		return "", fmt.Errorf("%w: job %s of cluster %s", errNoLogPath, number, h.cluster)
	}

	return record.LogPath, nil
}

// launchRecord reads the queue record of a job, then checks the launch hash, so a cluster that came back between the two reads is seen.
// A queue that cannot be read on a cluster that is gone or replaced gives an error that wraps host.ErrLost.
func (h *Host) launchRecord(ctx context.Context, job jobwait.Job) (queueRecord, bool, error) {
	hash, number := launchAndNumber(job)

	record, listed, err := h.record(ctx, number)
	if err != nil {
		if lost := h.sameLaunch(ctx, hash); errors.Is(lost, host.ErrLost) {
			err = fmt.Errorf("%w: %w", lost, err)
		}

		return queueRecord{}, false, err
	}

	return record, listed, h.sameLaunch(ctx, hash)
}

// Drain makes the host refuse new jobs: it writes a marker file in the login folder of the head node. Running jobs finish. SkyPilot has no node drain. The marker is empty, so the note is not used.
func (h *Host) Drain(ctx context.Context, _ model.DrainNote) error {
	_, err := h.link.Remote(ctx, "sh", "sh", "-c", "mkdir -p "+stateFolder+" && touch "+drainMarker)

	return err
}

// Resume makes the host take jobs again: it removes the marker file of Drain.
func (h *Host) Resume(ctx context.Context) error {
	_, err := h.link.Remote(ctx, "rm", "rm", "-f", drainMarker)

	return err
}

// draining reports whether the marker file of Drain exists on the head node.
func (h *Host) draining(ctx context.Context) (bool, error) {
	result := h.link.Exec(ctx, "sh", "-c", host.ThereScript+`there "$1"`, "sh", drainMarker)
	if err := h.link.Drop(result); err != nil {
		return false, err
	}

	switch result.ExitCode {
	case 0:
		return true, nil
	case 1:
		return false, nil
	}

	return false, link.Failure("drain marker", result)
}

// readings asks the head node whether the host drains and how much disk is free. The cluster is up.
func (h *Host) readings(ctx context.Context) (model.HostStatus, error) {
	draining, err := h.draining(ctx)
	if err != nil {
		return model.HostStatus{}, err
	}

	disk, err := h.disk(ctx)
	if err != nil {
		return model.HostStatus{}, err
	}

	state := model.HostUp
	if draining {
		state = model.HostDraining
	}

	return model.HostStatus{State: state, Disk: disk}, nil
}

// disk reads the free space of the login folder and of the temporary folder of the head node.
func (h *Host) disk(ctx context.Context) (model.DiskReading, error) {
	out, err := h.link.Remote(ctx, "df", "sh", "-c", host.DiskScript, "sh", ".")
	if err != nil {
		return model.DiskReading{}, err
	}

	return host.ParseDisk(out)
}

// unproven is the proof of a read that proves nothing: the note says why and that the job may still run.
func (h *Host) unproven(id model.JobID, why string, err error) model.LostProof {
	note := fmt.Sprintf("cluster %s: %s, so job %s may still run", h.cluster, why, id)
	if err != nil {
		note += fmt.Sprintf(" (%v)", err)
	}

	return model.LostProof{Note: note}
}
