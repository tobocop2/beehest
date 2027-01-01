// Package ssh is the host provider for a machine that the owner provides and beehest reaches over ssh. It creates and deletes nothing.
// A job runs as a transient systemd user unit, so the cgroup of the unit gives the kill of every process of the job, the run limit and the record of the result.
// The ssh command line is the link package; the wait for a job is the jobwait engine over the systemd reads.
package ssh

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// Name is the name the ssh host provider is chosen by. The host is a machine the owner provides and beehest reaches over ssh. beehest never creates or deletes it.
const Name model.HostProvider = "ssh"

var (
	// ErrLinger is returned by Up for a user whose linger is off. A user manager that stops at logout takes every unit with it.
	ErrLinger = errors.New("linger is off for the login user, so the user manager and every job stop at logout")
	// ErrSystemd is returned by Up for a machine that cannot run a transient user unit with a log file.
	ErrSystemd = errors.New("the machine cannot run jobs as systemd user units")
	// ErrDraining is returned by Submit for a host that Drain marked.
	ErrDraining = errors.New("the host is draining and takes no new job")

	errJobFields = errors.New("a job needs a name and a command")
	errDrainText = errors.New("the machine did not say whether it is drained")
	errWorkRoot  = errors.New("the machine gave a login folder that is not one absolute path")
)

const (
	defaultPoll    = 10 * time.Second
	stopTimeout    = 30 // seconds that systemd waits for a unit after SIGTERM before SIGKILL
	stopNotLoaded  = 5  // the exit status of systemctl stop for a unit that is not loaded
	loadedState    = "loaded"
	logTailBytes   = 16384
	stateFolder    = ".beehest"
	canceledSuffix = ".canceled"
	logSuffix      = ".log"
)

// drainNoteBytes is the most bytes that a read takes of the drain marker. Each note that Drain writes is shorter.
const drainNoteBytes = "512"

// drainScript makes the marker of a drain with its whole note in one step, and changes no marker that exists. Its arguments are the marker and the line of the note.
// In the C locale, dash 0.5.13 changes a letter such as "ü" in a value that is no argument of a command: x=$y, x=$(command) and a redirect target. So tee writes the file.
const drainScript = `printf '%s\n' "$2" | tee "$1.$$" > /dev/null && { ln "$1.$$" "$1" || test -e "$1"; }; rc=$?; rm -f "$1.$$"; exit "$rc"`

// The last line that noteScript prints.
const (
	noteOpen    = "open"
	noteDrained = "drained"
)

// noteScript prints noteOpen for a host with no drain marker, or the text of the marker and then noteDrained on a line of its own. It fails for a marker
// that it cannot read, and when it cannot tell whether there is one (see host.ThereScript). Its argument is the marker.
// The text goes straight to the output, because a shell variable can change it (see drainScript). The word comes last, because only the read itself says whether the marker is there.
const noteScript = host.ThereScript + `if head -c ` + drainNoteBytes + ` "$1"; then printf '\n%s\n' ` + noteDrained + `; elif there "$1"; then exit 1; else echo ` + noteOpen + `; fi`

// Host is a machine with systemd that beehest reaches over ssh.
//
// Up is the first call; it checks the machine and makes the state folder in the work root, and changes nothing else on the machine.
// Down sends nothing: beehest did not create the machine and never deletes it. A caller releases the host with Teardown, which banks the work.
type Host struct {
	config model.HostConfig
	values block
	link   *link.Link
	nonce  func() string
	bank   func(ctx context.Context) error
	engine *jobwait.Engine
	clock  jobwait.Clock

	readTimeout time.Duration
	// log gets a line when a job starts to wait and when the job that has its place changes, and the warnings of the bank.
	// lostLog gets the warning for a commit that goes away, and is nil for a host with no logger, which asks no question.
	log, lostLog *slog.Logger

	mu   sync.Mutex
	root string // the work root, once read
	// waits holds, for each job that waits, what the host last said about its wait.
	waits map[string]waitSeen
}

// settings are the production values that an Option replaces. They are for tests.
type settings struct {
	clock jobwait.Clock
	// bank is the bank of the stop of the host, and jobBank the one at the end of a job that has no folder.
	bank, jobBank func(ctx context.Context) error

	nonce func() string
	log   *slog.Logger
	// readTimeout bounds one ReadLoad call.
	readTimeout time.Duration
	// controlFolder makes the folder of the socket of the shared ssh connection. Nil turns the sharing off.
	controlFolder func() (string, error)
}

type Option func(*settings)

// WithControlFolder sets the function that makes the folder of the socket that the calls of the host share one ssh connection through. The host calls it only when it shares a connection: without it each call opens its own connection.
func WithControlFolder(folder func() (string, error)) Option {
	return func(s *settings) { s.controlFolder = folder }
}

// WithLogger sets the log that gets a line when a job waits, and a warning when the kill of a job's processes fails and the bank works, or when a commit goes away during a bank.
func WithLogger(log *slog.Logger) Option { return func(s *settings) { s.log = log } }

func WithReadTimeout(d time.Duration) Option { return func(s *settings) { s.readTimeout = d } }

func WithClock(clock jobwait.Clock) Option { return func(s *settings) { s.clock = clock } }

// WithBank sets the bank of the work root, at the end of a job and at the stop of the host.
func WithBank(bank func(context.Context) error) Option {
	return func(s *settings) { s.bank, s.jobBank = bank, bank }
}

func WithNonce(nonce func() string) Option { return func(s *settings) { s.nonce = nonce } }

// New returns the host for the machine. target is the ssh alias, or a label when `host.ssh.address` names the machine. runner is the ssh command line.
// It runs nothing, so a check of the config needs no network. A setting that could change a command line is refused.
func New(target string, config model.HostConfig, ssh proc.Runner, opts ...Option) (*Host, error) {
	values, err := checkConfig(config)
	if err != nil {
		return nil, err
	}

	h := &Host{config: config, values: values}
	set := h.settingsOf(opts)

	h.link, err = machineLink(target, values, config.Credentials, ssh, set.controlFolder)
	if err != nil {
		return nil, err
	}

	h.nonce, h.bank, h.readTimeout, h.clock = set.nonce, set.bank, set.readTimeout, set.clock
	h.engine = jobwait.New(scheduler{h}, h.release, h.reap, set.clock, jobwait.ScopedBank(set.jobBank, h.bankFolder), time.Duration(config.StaleMinutes)*time.Minute, jobwait.Limits{LostAfter: config.LostAfter, StopLimit: config.StopLimit}, set.log)
	h.log, h.lostLog = cmp.Or(set.log, slog.New(slog.DiscardHandler)), set.log

	return h, nil
}

// settingsOf returns the defaults of the host with the options applied.
func (h *Host) settingsOf(opts []Option) settings {
	set := settings{clock: jobwait.Clock{Poll: defaultPoll, Now: time.Now, Sleep: proc.Sleep}, bank: h.bankWork, jobBank: h.bankAfterJob, nonce: rand.Text, readTimeout: defaultReadTimeout}

	for _, opt := range opts {
		opt(&set)
	}

	return set
}

// machineLink returns the link to the machine. The folder of the shared connection is made only when the host shares one.
func machineLink(target string, s block, credentials model.HostCredentials, ssh proc.Runner, folder func() (string, error)) (*link.Link, error) {
	shared, err := link.Options{
		Block: string(Name), At: s.at, Address: s.address, User: s.user, Identity: s.identity, KnownHosts: s.knownHosts, Port: s.port,
		ControlPersist: s.controlPersist,
	}.Share(credentials, folder)
	if err != nil {
		return nil, err
	}

	l, err := link.ForMachine(target, shared, ssh)
	if err != nil {
		return nil, err
	}

	return l.WithCredentials(credentials), nil
}

// checkConfig reads the block of the config and returns it. It refuses a work root that systemd or the shell would change: systemd expands a percent sign in a path, and a dollar sign is no path.
// The block decode has already refused a work root that is not absolute.
func checkConfig(config model.HostConfig) (block, error) {
	values, err := decodeBlock(config.Block)
	if err != nil {
		return block{}, err
	}

	switch {
	case config.MaxRun < time.Second:
		return block{}, fmt.Errorf("%w: `host.max_run` must be at least one second", link.ErrConfig)
	case strings.ContainsAny(values.workRoot, "%$"):
		return block{}, link.Refusal(values.at, "`host.ssh.work_root` %q must not hold a percent or dollar sign, which systemd and the shell would expand", values.workRoot)
	}

	return values, nil
}

// run runs one command on the machine and returns what it printed. A dropped link wraps link.ErrDropped. Any other failure wraps link.ErrCommand.
func (h *Host) run(ctx context.Context, name string, words ...string) (string, error) {
	result := h.link.Exec(ctx, words...)
	if err := h.link.Drop(result); err != nil {
		return "", err
	}

	if result.ExitCode != 0 {
		return "", link.Failure(name, result)
	}

	return result.Stdout, nil
}

// CheckCredentials refuses a host declared credentials = "none" that ssh would give a credential of the owner. It connects to nothing.
func (h *Host) CheckCredentials(ctx context.Context) error { return h.link.CheckCredentials(ctx) }

// Up checks that the machine answers, that linger is on for the login user, that the user manager runs, that systemd is new enough,
// and that the work root exists with the state folder in it. beehest never turns linger on: it is a setting of the owner of the machine.
// A host declared credentials = "none" is checked first, before any call reaches it.
func (h *Host) Up(ctx context.Context) error {
	if err := h.CheckCredentials(ctx); err != nil {
		return err
	}

	user, err := h.run(ctx, "id", "id", "-un")
	if err != nil {
		return fmt.Errorf("cannot reach the host. Check that `ssh %s` works from this computer: %w", h.target(), err)
	}

	user = model.FirstLine(user)
	if err = h.checkTools(ctx, user); err != nil {
		return err
	}

	_, err = h.stateDir(ctx)

	return err
}

// checkTools checks what the host needs to run a job: linger for the user, systemd and flock, and the controllers and pressure file that the admission keys need.
func (h *Host) checkTools(ctx context.Context, user string) error {
	if err := h.checkLinger(ctx, user); err != nil {
		return err
	}

	if err := h.checkSystemd(ctx); err != nil {
		return err
	}

	if err := h.link.CheckFlock(ctx); err != nil {
		return err
	}

	return h.checkLimits(ctx)
}

func (h *Host) target() string { return h.link.Target() }

func (h *Host) checkLinger(ctx context.Context, user string) error {
	out, err := h.run(ctx, "loginctl", "loginctl", "show-user", user, "-p", "Linger")
	if err != nil {
		return err
	}

	on, err := parseLinger(out)
	if err != nil {
		return err
	}

	if !on {
		return fmt.Errorf("%w. Ask the owner of the machine to run `loginctl enable-linger %s` there, then run this again. beehest does not change the setting", ErrLinger, user)
	}

	return nil
}

func (h *Host) checkSystemd(ctx context.Context) error {
	result := h.link.Exec(ctx, "systemctl", "--user", "is-system-running")
	if err := h.link.Drop(result); err != nil {
		return err
	}

	// A user manager with a failed unit reports degraded and exits non-zero. It still runs jobs.
	if state := strings.TrimSpace(result.Stdout); state != systemdRunning && state != "degraded" {
		return fmt.Errorf("%w: `systemctl --user is-system-running` gave %q. Start the user manager of the login user", ErrSystemd, model.FirstLine(result.Stdout+result.Stderr))
	}

	return h.checkVersion(ctx)
}

func (h *Host) checkVersion(ctx context.Context) error {
	out, err := h.run(ctx, "systemd-run", "systemd-run", "--version")
	if err != nil {
		return err
	}

	version, err := parseSystemd(out)
	if err != nil {
		return err
	}

	if version < minSystemd {
		return fmt.Errorf("%w: systemd %d is older than %d, which a job log needs", ErrSystemd, version, minSystemd)
	}

	return nil
}

// stateDir returns the folder under the work root where the logs and markers of beehest live, and makes it.
func (h *Host) stateDir(ctx context.Context) (string, error) {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return "", err
	}

	dir := path.Join(root, stateFolder)
	_, err = h.run(ctx, "mkdir", "mkdir", "-p", dir)

	return dir, err
}

// MachineGiven says that the owner provides the machine. beehest cannot start it, so a machine that does not answer is unreachable, not absent.
func (*Host) MachineGiven() bool { return true }

// Status reports the machine absent when ssh cannot connect, draining when Drain marked it, and its free disk space.
// A df answer that does not parse is a reading that is not readable, which the guards refuse.
func (h *Host) Status(ctx context.Context) (model.HostStatus, error) {
	status, err := h.readings(ctx)
	if errors.Is(err, link.ErrDropped) {
		return model.HostStatus{State: model.HostAbsent}, nil
	}

	return status, err
}

// readable is the disk reading of the df answer, and the zero reading, which is not readable, for an answer that does not parse.
func readable(out string) model.DiskReading {
	disk, err := host.ParseDisk(out)
	if err != nil {
		return model.DiskReading{}
	}

	return disk
}

func (h *Host) readings(ctx context.Context) (model.HostStatus, error) {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return model.HostStatus{}, err
	}

	out, err := h.run(ctx, "df", "sh", "-c", host.UnitDiskScript, "sh", root)
	if err != nil {
		return model.HostStatus{}, err
	}

	state, err := h.upOrDraining(ctx)
	if err != nil {
		return model.HostStatus{}, err
	}

	return model.HostStatus{State: state, Disk: readable(out)}, nil
}

func (h *Host) upOrDraining(ctx context.Context) (model.HostState, error) {
	_, draining, err := h.DrainNote(ctx)
	if err != nil || !draining {
		return model.HostUp, err
	}

	return model.HostDraining, nil
}

// drainFile is the path of the drain marker under the work root.
func drainFile(root string) string { return path.Join(root, stateFolder, host.DrainMarker) }

// Down sends nothing and stops no job. beehest did not create the machine, so it never deletes it.
func (*Host) Down(context.Context) error { return nil }

// Teardown banks the work of the machine to `host.private_remote` and leaves the machine up. It is the release of a host that beehest does not own:
// host.Teardown cannot be used, as it ends with an audit that the host is gone.
func (h *Host) Teardown(ctx context.Context) error {
	if err := h.bank(ctx); err != nil {
		return fmt.Errorf("host keeps its work: %w", err)
	}

	return nil
}

// bankWork banks the work of the machine before the host stops. git and find run on the machine through ssh, from the work root.
func (h *Host) bankWork(ctx context.Context) error {
	return h.onRoot(ctx, func(root string) error {
		return host.BankAll(ctx, h.link.Runner("git"), h.link.Runner("find"), root, h.config.PrivateRemote, host.WithRepoBudget(h.config.BankBudget))
	})
}

// bankAfterJob banks the work of the machine at the end of a job that has no folder. The folders of jobs that run are left out.
func (h *Host) bankAfterJob(ctx context.Context) error {
	return h.onRoot(ctx, func(root string) error {
		return host.BankAfterJob(ctx, h.link.Runner("git"), h.link.Runner("find"), h.link.Runner("sh"), root, h.config.PrivateRemote, host.WithRepoBudget(h.config.BankBudget), h.lostWarnings())
	})
}

// onRoot runs bank with the work root of the machine.
func (h *Host) onRoot(ctx context.Context, bank func(root string) error) error {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return err
	}

	return bank(root)
}

// bankFolder banks the work in one folder of the machine, the folder of a job. A folder that is gone holds no work.
func (h *Host) bankFolder(ctx context.Context, folder string) error {
	return host.BankFolder(ctx, h.link.Runner("git"), h.link.Runner("find"), h.link.Runner("test"), folder, h.config.PrivateRemote, host.WithRepoBudget(h.config.BankBudget), h.lostWarnings())
}

// lostWarnings sends the warning for a commit that goes away during the bank to the log of the host. A host with no log asks no question.
func (h *Host) lostWarnings() host.ScanOption {
	return host.WithLostWarnings(h.link.Runner("sh"), h.lostLog)
}

// WorkRoot is the absolute path where the repositories live: `host.ssh.work_root`, or the login folder of the machine.
// A folder that starts with ~/ is read against the login folder. The folder must exist. The path is read once and is the same in every call.
func (h *Host) WorkRoot(ctx context.Context) (string, error) {
	h.mu.Lock()
	root := h.root
	h.mu.Unlock()

	if root != "" {
		return root, nil
	}

	root, err := h.resolveRoot(ctx)
	if err != nil {
		return "", err
	}

	h.mu.Lock()
	h.root = root
	h.mu.Unlock()

	return root, nil
}

func (h *Host) resolveRoot(ctx context.Context) (string, error) {
	configured := h.values.workRoot

	if path.IsAbs(configured) {
		return h.existing(ctx, configured)
	}

	login, err := h.loginFolder(ctx)
	if err != nil {
		return "", err
	}

	if configured == "" {
		return login, nil
	}

	return h.existing(ctx, path.Join(login, strings.TrimPrefix(configured, "~/")))
}

func (h *Host) loginFolder(ctx context.Context) (string, error) {
	out, err := h.run(ctx, "pwd", "pwd", "-P")
	if err != nil {
		return "", err
	}

	lines := model.NonEmptyLines(out)
	if len(lines) != 1 || !path.IsAbs(lines[0]) {
		return "", fmt.Errorf("%w: %q", errWorkRoot, model.FirstLine(out))
	}

	return lines[0], nil
}

func (h *Host) existing(ctx context.Context, root string) (string, error) {
	if _, err := h.run(ctx, "test", "test", "-d", root); err != nil {
		return "", fmt.Errorf("the work root %s does not exist on the host: %w", root, err)
	}

	return root, nil
}

// Submit starts the command as a transient unit of the login user and returns the unit name as the job id.
// The command travels as base64 and the unit runs it with eval, because systemd expands a dollar sign in a command line before the shell sees it.
// --remain-after-exit keeps the finished unit loaded, so its result stays readable. A unit that is not kept reads as gone, like a lost one.
func (h *Host) Submit(ctx context.Context, spec model.JobSpec) (model.JobID, error) {
	if err := checkSpec(spec); err != nil {
		return "", err
	}

	root, err := h.WorkRoot(ctx)
	if err != nil {
		return "", err
	}

	return h.start(ctx, root, spec)
}

// checkSpec refuses a job with no name or no command, a job with a slot that is not valid, and a job with a folder that is not an absolute path.
func checkSpec(spec model.JobSpec) error {
	if spec.Name == "" || spec.Command == "" {
		return errJobFields
	}

	if err := spec.Slot.Check(); err != nil {
		return err
	}

	return jobwait.CheckFolder(spec.Folder)
}

// refuseDraining returns ErrDraining when Drain marked the host. The text names the person of the drain and the commands that end it.
func (h *Host) refuseDraining(ctx context.Context) error {
	note, draining, err := h.DrainNote(ctx)
	if err != nil || !draining {
		return err
	}

	return fmt.Errorf("%w: the host %s is %s. Run `beehest host resume %s`, then `beehest resume <item>`", ErrDraining, h.target(), note, h.target())
}

// start runs the unit of spec, or finds the one that an earlier Submit of the same key started. A drain refuses only a new unit.
func (h *Host) start(ctx context.Context, root string, spec model.JobSpec) (model.JobID, error) {
	unit, held, err := h.unitOf(ctx, spec.Key)
	if err == nil && !held {
		err = h.startNew(ctx, root, unit, spec)
	}

	if err != nil {
		return "", err
	}

	return model.JobID(jobwait.Job{ID: unit, Folder: spec.Folder}.String()), nil
}

// startNew runs a unit that the host does not hold yet, unless the host is draining.
func (h *Host) startNew(ctx context.Context, root, unit string, spec model.JobSpec) error {
	if err := h.refuseDraining(ctx); err != nil {
		return err
	}

	dir, err := h.stateDir(ctx)
	if err != nil {
		return err
	}

	if err := h.clearEnd(ctx, path.Join(dir, unit), spec.Key); err != nil {
		return err
	}

	return h.runUnit(ctx, root, dir, unit, spec)
}

// clearEnd removes the cancel marker and the recorded end of an earlier job of the key. The new unit has the same name, so its wait would read them as its own end.
// A job with no key has a new name and no earlier end.
func (h *Host) clearEnd(ctx context.Context, base, key string) error {
	if key == "" {
		return nil
	}

	words := []string{"rm", "-f", base + canceledSuffix}
	for _, state := range recordedStates() {
		words = append(words, base+"."+string(state))
	}

	_, err := h.run(ctx, words[0], words...)

	return err
}

// runUnit starts the transient unit that runs the command of spec.
func (h *Host) runUnit(ctx context.Context, root, dir, unit string, spec model.JobSpec) error {
	admission := host.Admission{MaxPressure: h.config.MaxMemoryPressure, TargetLoad: h.config.TargetLoad}
	script := host.GuardedJob{Slot: spec.Slot, Admission: admission, State: dir, Unit: unit, Command: spec.Command, Key: spec.Key}.Script()
	encoded := base64.StdEncoding.EncodeToString([]byte(script))

	words := []string{
		"systemd-run", "--user", "--quiet", "--unit=" + unit, "--remain-after-exit",
		"-p", "RuntimeMaxSec=" + strconv.FormatInt(h.config.RunLimitSeconds(), 10), "-p", "TimeoutStopSec=" + strconv.Itoa(stopTimeout),
		"-p", "WorkingDirectory=" + root, "-p", "StandardOutput=append:" + path.Join(dir, unit+logSuffix), "-p", "StandardError=inherit",
	}
	words = append(words, limitProps(h.config, spec.Slot)...)
	words = append(words, "--", "sh", "-c", `eval "$(printf %s `+encoded+` | base64 -d)"`)

	_, err := h.run(ctx, "systemd-run", words...)

	return err
}

// unitOf returns the unit name of a job and whether systemd already holds that unit. A job with no key gets a new name from the nonce and is never held.
func (h *Host) unitOf(ctx context.Context, key string) (string, bool, error) {
	if key == "" {
		return "beehest-" + h.nonce(), false, nil
	}

	unit := "beehest-" + jobwait.KeyDigest(key)
	held, err := h.holds(ctx, unit)

	return unit, held, err
}

// holds reports whether systemd holds the unit: a job that an earlier Submit of the same key started, and that no release has removed.
func (h *Host) holds(ctx context.Context, unit string) (bool, error) {
	out, err := h.run(ctx, "systemctl show", "systemctl", "--user", "show", "-p", "LoadState", "--value", unit)
	if err != nil {
		return false, err
	}

	return strings.TrimSpace(out) == loadedState, nil
}

// Wait polls the unit until the job has a final state. See jobwait for the states, the lost, stale and died limits, and the bank.
// A unit is ended (stopped and reset) after the bank. The first poll that reads a final state records it beside the log,
// so a second Wait for the same id, such as a replay after a crash, reads the same result.
// Wait refuses an id that Submit did not return.
func (h *Host) Wait(ctx context.Context, id model.JobID) (model.JobState, error) {
	job, err := parseJobID(id)
	if err != nil {
		return model.JobUnknown, err
	}

	state, err := h.engine.Wait(ctx, job)

	return state, cmp.Or(err, h.endedWaiting(job.ID, state))
}

// Cancel writes the marker of the cancel, stops the unit, waits until the processes are gone, banks the work and ends the unit.
// systemctl stop signals the whole cgroup of the unit, so a process that called setsid is stopped too.
func (h *Host) Cancel(ctx context.Context, id model.JobID) error {
	job, err := parseJobID(id)
	if err != nil {
		return err
	}

	return h.engine.Cancel(ctx, job)
}

// LostProof writes the marker of the cancel and stops the unit, as Cancel does, but it never waits, banks or reads the log: a host that came back
// at the same alias may hold none of the work. A stop that answers (exit 0, or 5 for a unit that is not loaded) is the proof that the job no longer runs.
// A step that fails, such as a link that is down, is no proof, and the note says which one. After the stop it releases the unit, so no failed unit stays;
// a release that fails does not undo the stop, and the note names it.
func (h *Host) LostProof(ctx context.Context, id model.JobID) (model.LostProof, error) {
	job, err := parseJobID(id)
	if err != nil {
		return model.LostProof{}, err
	}

	if err = (scheduler{h}).Stop(ctx, job); err != nil {
		return model.LostProof{Note: fmt.Sprintf("job %s: no stop answered, so it may still run (%v)", job.ID, err)}, nil
	}

	proof := model.LostProof{Kind: model.LostStopped, Note: fmt.Sprintf("job %s: the stop answered", job.ID)}

	if err = h.release(ctx, job); err != nil {
		proof.Note += fmt.Sprintf(", but the unit is not released (%v)", err)
	}

	return proof, nil
}

// Log returns the end of the log of a job: at most logTailBytes bytes of it, as model.LogEnd gives them.
func (h *Host) Log(ctx context.Context, id model.JobID) (string, error) {
	job, err := parseJobID(id)
	if err != nil {
		return "", err
	}

	base, err := h.base(ctx, job)
	if err != nil {
		return "", err
	}

	read, err := h.run(ctx, "tail", "tail", "-c", strconv.Itoa(logTailBytes), base+logSuffix)

	return model.LogEnd(read, logTailBytes), err
}

// LogPath returns the path of the log of a job on the host.
func (h *Host) LogPath(ctx context.Context, id model.JobID) (string, error) {
	job, err := parseJobID(id)
	if err != nil {
		return "", err
	}

	base, err := h.base(ctx, job)
	if err != nil {
		return "", err
	}

	return base + logSuffix, nil
}

// base is the path of the files of a job without a suffix: its log and its cancel marker.
func (h *Host) base(ctx context.Context, job jobwait.Job) (string, error) {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return "", err
	}

	return path.Join(root, stateFolder, job.ID), nil
}

// Drain makes the host refuse new jobs by a marker file in the state folder, which holds the note. Running jobs finish, and a job that waits does not start.
// It is a file, not a system setting, because beehest changes nothing on the machine beyond its own folder. A host that is drained already keeps its first note.
func (h *Host) Drain(ctx context.Context, note model.DrainNote) error {
	dir, err := h.stateDir(ctx)
	if err != nil {
		return err
	}

	_, err = h.run(ctx, "drain", "sh", "-c", drainScript, "sh", path.Join(dir, host.DrainMarker), note.Line())

	return err
}

// DrainNote returns the note of the drain and whether the host is draining. A marker with no text gives the zero note.
func (h *Host) DrainNote(ctx context.Context) (model.DrainNote, bool, error) {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return model.DrainNote{}, false, err
	}

	out, err := h.run(ctx, "drain note", "sh", "-c", noteScript, "sh", drainFile(root))
	if err != nil {
		return model.DrainNote{}, false, err
	}

	return parseNote(out)
}

// parseNote reads what noteScript prints: the last line says whether the host is draining, and the text before it is the marker.
func parseNote(out string) (model.DrainNote, bool, error) {
	out = strings.TrimSuffix(out, "\n")
	last := strings.LastIndex(out, "\n") + 1

	switch out[last:] {
	case noteOpen:
		return model.DrainNote{}, false, nil
	case noteDrained:
		return model.ParseDrainNote(out[:last]), true, nil
	}

	return model.DrainNote{}, false, errDrainText
}

// Resume makes the host take jobs again.
func (h *Host) Resume(ctx context.Context) error {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return err
	}

	_, err = h.run(ctx, "rm", "rm", "-f", drainFile(root))

	return err
}

// release ends the unit of a job after its work is banked. reset-failed unloads a failed unit and stop unloads a finished one.
// The first exits non-zero for a unit that is gone, and the goal is the absence of the unit, so only a dropped link is an error.
func (h *Host) release(ctx context.Context, job jobwait.Job) error {
	if err := h.link.Drop(h.link.Exec(ctx, "systemctl", "--user", "reset-failed", job.ID)); err != nil {
		return err
	}

	return h.stop(ctx, job)
}

// stop stops the unit. An exit status of 5 is a unit that is not loaded: it is already stopped.
func (h *Host) stop(ctx context.Context, job jobwait.Job) error {
	return h.unitCall(h.link.Exec(ctx, "systemctl", "--user", "stop", job.ID), "systemctl stop")
}

// reap kills every process of the unit, before the bank, so a process that the job left behind cannot outlive a bank that fails.
// An exit status of 5 is a unit that is not loaded: it has no process.
func (h *Host) reap(ctx context.Context, job jobwait.Job) error {
	return h.unitCall(h.link.Exec(ctx, append([]string{"systemctl"}, proc.KillArgs(job.ID)...)...), "systemctl kill")
}

// unitCall returns the error of a systemctl call on a unit. A dropped link is an error, and so is any exit status except 0 and 5, the status of a unit that is not loaded.
func (h *Host) unitCall(result model.CommandResult, name string) error {
	if err := h.link.Drop(result); err != nil {
		return err
	}

	if result.ExitCode != 0 && result.ExitCode != stopNotLoaded {
		return link.Failure(name, result)
	}

	return nil
}

type scheduler struct{ h *Host }

// Observe reads the cancel marker, the properties of the unit and the size of its log in one ssh call.
func (s scheduler) Observe(ctx context.Context, job jobwait.Job) (model.JobState, int64, error) {
	base, err := s.h.base(ctx, job)
	if err != nil {
		return model.JobUnknown, -1, err
	}

	r, size, err := s.read(ctx, job, base)
	if err != nil {
		return model.JobUnknown, -1, err
	}

	state, err := r.state()
	if err == nil {
		err = s.record(ctx, base, r, state)
		s.noteWait(ctx, job.ID, r, state)
	}

	return state, size, err
}

// read runs the poll script on the host and parses what it printed.
func (s scheduler) read(ctx context.Context, job jobwait.Job, base string) (reading, int64, error) {
	out, err := s.h.run(ctx, "systemctl show", "sh", "-c", observeShell, "sh", job.ID, base)
	if err != nil {
		return reading{}, -1, err
	}

	return parseReading(out)
}

// record writes the final state of a job beside its log before the unit is released, so a later read of the job still has its result.
func (s scheduler) record(ctx context.Context, base string, r reading, state model.JobState) error {
	if r.recorded == state || !isRecorded(state) {
		return nil
	}

	_, err := s.h.run(ctx, "touch", "touch", base+"."+string(state))

	return err
}

// Stop writes the marker of the cancel and then stops the unit. The marker comes first, so a stopped unit is never read as a success.
// It makes the state folder first: a machine that never ran a job of beehest has none, and the marker cannot be written without it.
func (s scheduler) Stop(ctx context.Context, job jobwait.Job) error {
	dir, err := s.h.stateDir(ctx)
	if err != nil {
		return err
	}

	if _, err = s.h.run(ctx, "touch", "touch", path.Join(dir, job.ID+canceledSuffix)); err != nil {
		return err
	}

	return s.h.stop(ctx, job)
}

// LostAdvice is what a person does about a job whose wait ended as lost. The job may still run, so a second run needs a stop of the first one.
func (scheduler) LostAdvice(job jobwait.Job) string {
	return fmt.Sprintf("job %s may still run on the host. Check it with `systemctl --user status %s` on the host and stop it there with `systemctl --user stop %s`. Run it again only after the stop", job, job.ID, job.ID)
}

func (scheduler) StuckAdvice(job jobwait.Job) string {
	return fmt.Sprintf("Check it with `systemctl --user status %s` on the host and stop it again with `systemctl --user stop %s`", job.ID, job.ID)
}
