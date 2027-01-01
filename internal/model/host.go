package model

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ErrUndeclaredHost is returned when a run names a build host that the project file does not declare.
var ErrUndeclaredHost = errors.New("undeclared build host")

// DeclaredHosts is every build host that the project declares: its list, or its one host.
func (p Project) DeclaredHosts() []string {
	if len(p.BuildHosts) == 0 {
		return []string{p.BuildHost}
	}

	return p.BuildHosts
}

// HostFor returns the cluster that a run uses. An empty choice gives BuildHost, the default. A named cluster must be a declared host of the project.
// A project that builds here declares only "local", so a workflow that names its host "local" works, and a cluster name is refused.
func (p Project) HostFor(cluster string) (string, error) {
	if cluster == "" {
		return p.BuildHost, nil
	}

	declared := p.DeclaredHosts()

	if slices.Contains(declared, cluster) {
		return cluster, nil
	}

	return "", fmt.Errorf("%w %q for project %s: use one of %s", ErrUndeclaredHost, cluster, p.Name, strings.Join(declared, ", "))
}

// HostOf is the host block of a cluster: its own block when the project gives each cluster one, else the block that every cluster shares.
// With blocks per cluster it is nil for a cluster that has no block, as "local" may, and for one that the project does not declare. A shared block is given for any name,
// so a caller checks the name first (HostFor).
func (p Project) HostOf(cluster string) *HostConfig {
	if p.ClusterHosts != nil {
		return p.ClusterHosts[cluster]
	}

	return p.Host
}

// On is the project as a run on the cluster sees it: the cluster is its build host and the block of the cluster is its host block.
func (p Project) On(cluster string) Project {
	p.BuildHost, p.Host = cluster, p.HostOf(cluster)

	return p
}

// HostedClusters is every declared cluster that a provider serves, in the order of build_host. This machine is not one of them, with or without a host block.
func (p Project) HostedClusters() []string {
	return slices.DeleteFunc(slices.Clone(p.DeclaredHosts()), func(cluster string) bool {
		block := p.HostOf(cluster)

		return block == nil || block.Local
	})
}

// LocalBlock is the host block of this machine, or nil when the project declares none.
func (p Project) LocalBlock() *HostConfig {
	for _, cluster := range p.DeclaredHosts() {
		if block := p.HostOf(cluster); block != nil && block.Local {
			return block
		}
	}

	return nil
}

// FreeHost is the first declared cluster whose host block is credentials = "none", or empty when the project declares none.
func (p Project) FreeHost() string {
	for _, cluster := range p.DeclaredHosts() {
		if p.IsFree(cluster) {
			return cluster
		}
	}

	return ""
}

// IsFree says whether the host block of the cluster is credentials = "none".
func (p Project) IsFree(cluster string) bool {
	block := p.HostOf(cluster)

	return block != nil && block.Credentials == HostCredentialsNone
}

// PlacedHosts is the clusters that a gate with no chosen cluster may be placed among: every declared cluster when they share one host block, also when it has limits for some of them,
// and none when each cluster has its own block.
func (p Project) PlacedHosts() []string {
	if p.ClusterHosts != nil && !p.LikeHosts {
		return nil
	}

	return p.BuildHosts
}

// TakesGates says whether the cluster runs gates: its gate slot count is not 0, or it has no host block.
func (p Project) TakesGates(cluster string) bool {
	block := p.HostOf(cluster)

	return block == nil || block.GateSlots > 0
}

// GateHost is the build host of a gate with no chosen cluster before it is placed: the first cluster of PlacedHosts that takes gates, else the default build host.
func (p Project) GateHost() string {
	for _, cluster := range p.PlacedHosts() {
		if p.TakesGates(cluster) {
			return cluster
		}
	}

	return p.BuildHost
}

// HostProvider names a build host adapter that a project selects. The package of each host exports its name.
type HostProvider string

// MaxDiskFloorGB is the largest disk_floor_gb. It keeps the floor in bytes inside a 64-bit integer.
const MaxDiskFloorGB = 1 << 20

// GateClass is the slot class of the gates. It is reserved: `host.slots` cannot name it and a command call cannot use it.
const GateClass = "gate"

// DefaultClass is the slot class of a host job that names none. `host.slots` can set its count. A host that does not runs one job of the class at once.
const DefaultClass = "default"

// WholeHostSlots is the count in HostConfig.Slots of a class whose jobs take the whole host. A project file writes it as "all". One such job runs at once, and nothing runs beside it.
const WholeHostSlots = -1

// DefaultSlots is the count of the default slot class when `host.slots` does not name it.
const DefaultSlots = 1

// MaxTargetLoad is the largest host.target_load, in load average per core.
const MaxTargetLoad = 1000

// HostConfig is the [host] table of a project: the keys every provider shares, and the block of the chosen provider.
type HostConfig struct {
	// Local is true for the block of this machine. It has no Provider, and no adapter serves it.
	Local        bool
	Provider     HostProvider
	IdleMinutes  int
	StaleMinutes int // zero means the default of the provider
	MaxRun       time.Duration
	DiskFloorGB  int
	// DiskWaitMinutes is how long a job waits for free space when the disk is under the floor. Zero means the job is refused at once.
	DiskWaitMinutes int
	// BankBudget is the time that the bank scan gives to each repository on the host. Zero means the default of the host package.
	BankBudget time.Duration
	// LostJobWait is how long the engine waits for a proof that a lost job can no longer run. It is always set by the loader, from one minute to 24 hours.
	LostJobWait time.Duration
	// LostAfter is the time without an answered read before a wait for a job ends as lost. StopLimit is the time a job may take to end after a cancel.
	// The loader always sets both, above zero. Zero means the default of the config package.
	LostAfter, StopLimit time.Duration
	PrivateRemote        string
	// Slots is the number of jobs of each slot class that the host runs at once, or WholeHostSlots. The host refuses a class with the count 0. A class that is not a key has no slot on the host. It is nil when the block names none.
	Slots map[string]int
	// GateSlots is the number of gates that the host builds at once. The loader always sets it, from 0 to 1048576, and 1 is the default. A host with 0 takes no gate.
	GateSlots int
	// MaxMemoryPressure is the highest memory pressure, in percent, at which a job takes a slot. The loader sets it from 0 to 100. Zero turns the check off.
	MaxMemoryPressure int
	// TargetLoad is the highest load average per core at which a job takes a slot. The loader sets it from 0 to MaxTargetLoad. Zero turns the check off.
	TargetLoad float64
	// SlotMemory is the soft memory limit of a job, by slot class, as the project file writes the size: a whole number with an optional K, M, G or T.
	// A class that is not a key has no limit. It is nil when the block names none.
	SlotMemory map[string]string
	// SetupCommand is the command that runs once, in a clone of the project, when beehest creates the machine. Empty means no set-up. Only a provider that beehest creates takes it.
	SetupCommand string
	// CleanupCommand is the command of the project that frees disk space on a host under its disk floor. Empty means none. Only a provider that can run it takes it.
	CleanupCommand string
	// Block is the config block of the chosen provider, when the provider declares one and the project gave it. The provider reads its keys once, in its constructor.
	Block *Block
	// Credentials is HostCredentialsNone when the owner declares that the host gets no credential of the owner. It is empty otherwise.
	Credentials HostCredentials
}

// HostCredentials is what the owner declares about the credentials that a build host gets.
type HostCredentials string

// HostCredentialsNone declares that the host gets no credential of the owner: no agent, key, display, Kerberos credential or secret variable.
const HostCredentialsNone HostCredentials = "none"

// ErrUnknownHostCredentials is returned when text names no value of host.credentials.
var ErrUnknownHostCredentials = errors.New(`unknown value: the only value is "none"`)

// ParseHostCredentials returns the credentials value that text names.
func ParseHostCredentials(text string) (HostCredentials, error) {
	if text == string(HostCredentialsNone) {
		return HostCredentialsNone, nil
	}

	return "", fmt.Errorf("%w; got %q", ErrUnknownHostCredentials, text)
}

// RunLimitSeconds is MaxRun in whole seconds, rounded up, so the limit that a host or a wrap writes is never shorter than MaxRun.
// It divides first and adds one for a rest, so it cannot overflow for any MaxRun.
func (h HostConfig) RunLimitSeconds() int64 {
	seconds := int64(h.MaxRun / time.Second)
	if h.MaxRun%time.Second > 0 {
		seconds++
	}

	return seconds
}

// The host key policies of the ssh link. Neither one accepts a host key that changed.
const (
	KnownHostsStrict    = "strict"
	KnownHostsAcceptNew = "accept-new"
)

// The kinds of LostProof. An empty Kind is no proof.
const (
	// LostStopped means the host answered a stop of the job, so the job no longer runs.
	LostStopped = "stopped"
	// LostEnded means the scheduler names a final state for the job.
	LostEnded = "ended"
	// LostGone means the host that ran the job no longer exists.
	LostGone = "gone"
)

// LostProof is what a host adapter read about a job whose wait ended as lost. A Kind that is not empty is the proof that the job can no longer run.
// An empty Kind is no proof, for example while the link to the host is down; Note then holds the text of the error that stopped the read.
// No proof is a value, not a failed call. The fields are plain values, so the proof survives a recorded step.
type LostProof struct {
	Kind string
	Note string
	// NoRecord means the scheduler answered and holds no record of the job. It is no proof by itself: the record of a job can come late.
	NoRecord bool
}

// HostState is whether a build host exists and takes jobs.
type HostState string

// ErrHostState is the error of a start over a host that is neither absent nor up.
var ErrHostState = errors.New("the host is not absent or up")

// The states of a build host.
const (
	HostAbsent   HostState = "absent"
	HostUp       HostState = "up"
	HostDraining HostState = "draining"
)

// RemnantKind is the kind of thing that a provider still holds of a host.
type RemnantKind string

// The kinds of remnant.
const (
	RemnantInstance RemnantKind = "instance"
	RemnantDisk     RemnantKind = "disk"
)

// Remnant is one instance or disk that a provider still holds of a host. State is the state that the provider reports for it.
type Remnant struct {
	Kind  RemnantKind
	Name  string
	State string
}

// String names the remnant by its kind, name and state.
func (r Remnant) String() string {
	return fmt.Sprintf("%s %s (%s)", r.Kind, r.Name, r.State)
}

// DiskReading is the free space of the build host. A reading that Readable is false for must not be used.
type DiskReading struct {
	FreeBytes uint64
	Readable  bool
	// TempFolder is the mount point of the file system of the temporary folder that a job of the host uses, and TempFreeBytes is its free space.
	// TempFolder is empty when both folders are on one file system, and when the provider does not read it.
	TempFolder    string
	TempFreeBytes uint64
	// NoInodes and TempNoInodes are true for a file system of the work folder or of the temporary folder with no free inode.
	NoInodes     bool
	TempNoInodes bool
}

// HostStatus is what a build host reports about itself.
type HostStatus struct {
	State HostState
	Disk  DiskReading
}

// SlotHolder is one slot of a class that a job holds on a build host. Unit is empty when the holder has no job unit, for example when its process ended after the read of the lock. PID is 0 when the kernel names no holder.
type SlotHolder struct {
	Class string
	Lock  int
	PID   int
	Unit  string
	// Canceled is true for a holder that beehest canceled.
	Canceled bool
}

// HostLoad is one reading of how busy a build host is. Pressure is the memory pressure in percent and holds a figure only when PressureKnown is true.
type HostLoad struct {
	One, Five, Fifteen float64
	Cores              int
	Pressure           float64
	PressureKnown      bool
	Disk               DiskReading
	// Waiting is the number of jobs that wait for a slot or for admission.
	Waiting int
	Held    []SlotHolder
	// Draining says that the drain marker is on the host, so the host takes no new job. Drain is the note of the marker.
	Draining bool
	Drain    DrainNote
	Whole    WholeHostUse
	// Cleanup is the last run of the cleanup command. The zero value means that the host has no record of one.
	Cleanup Cleanup
	// Shared holds each job that shares the lock of the whole host, with a slot or with none. A job that takes the whole host waits for them.
	Shared []HostUnit
	// Waits holds each job that waits on the host.
	Waits []HostWait
}

// WholeHostUse is a job that has the whole host, or that waits for it when Waiting is true. Unit is empty when the host names no job. The zero value means that no job asks for the whole host.
type WholeHostUse struct {
	Held    bool
	Waiting bool
	Unit    string
	// Canceled is true for a job that beehest canceled.
	Canceled bool
}

// JobID names one job on a build host. Only the adapter that returned it reads it. A caller stores it as it is and gives it back to any
// handle of the same host, also after a restart, so an adapter keeps in the id all it needs to find the job again.
type JobID string

// JobMarker is the file that a job writes in its folder on a build host after it holds the lock of the folder.
// So a folder with the marker and a free lock belongs to a job that is gone.
const JobMarker = ".beehest-job"

// JobSpec is one job to run on a build host.
type JobSpec struct {
	Name    string
	Command string
	// Key names the call that submits the job. A Submit with the Key of a job that the host already holds returns that job and starts none.
	// An empty Key starts a new job at each Submit.
	Key string
	// Folder is the absolute path of the folder that the job works in. Wait and Cancel bank only this folder, so a job never reads the clone of another job.
	// Empty means the job has no folder of its own, and they bank the work root, except the folders of jobs that run.
	Folder string
	// Slot is the limit that the job takes on the host: at most Slot.Count jobs of Slot.Class run on the host at once, for every engine that uses it. The zero Slot means no limit.
	Slot Slot
}

// Slot is a slot class and its count. The zero value means no limit. Whole is true for a job that takes the whole host: nothing runs beside it.
type Slot struct {
	Class string
	Count int
	Whole bool
}

// SlotClassPattern is the class name that the host block accepts. A provider writes the name in a folder name on the host.
var SlotClassPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ErrBadSlot is the refusal of a job whose slot has no valid class or no count.
var ErrBadSlot = errors.New("a job slot needs a class name of letters, digits, dots, dashes and underscores, and a count above zero")

// Limited reports whether the slot limits the job.
func (s Slot) Limited() bool { return s != Slot{} }

// Check refuses a slot with a class that is not a plain name, or with a count below one. The zero Slot passes.
func (s Slot) Check() error {
	if !s.Limited() {
		return nil
	}

	if !SlotClassPattern.MatchString(s.Class) || s.Count < 1 {
		return fmt.Errorf("%w: got class %q and count %d", ErrBadSlot, s.Class, s.Count)
	}

	return nil
}

// JobState is where a job stands. The adapter reads it from the scheduler of the host.
type JobState string

// The states of a job. JobUnknown means the scheduler gave no answer that beehest can read.
const (
	JobPending   JobState = "pending"
	JobRunning   JobState = "running"
	JobSucceeded JobState = "succeeded"
	JobFailed    JobState = "failed"
	JobCanceled  JobState = "canceled"
	JobUnknown   JobState = "unknown"
	// JobDied means the scheduler holds no record of the job: nothing runs it and no result exists.
	JobDied JobState = "died"
	// JobStale means the log of the job did not grow for host.stale_minutes. The wait stopped the job.
	JobStale JobState = "stale"
	// JobTimedOut means the run limit (host.max_run) stopped the job: `timeout` ended it with exit status 124, or the scheduler did. It has no result.
	JobTimedOut JobState = "timed_out"
	// JobDiskFull means the host fell under its free-space floor while the job ran, and the wait stopped the job. It has no result: it is a problem of the host.
	JobDiskFull JobState = "disk_full"
	// JobLost means the link to the host stayed down. The job may still run on the host. It is not a final state of the job.
	JobLost JobState = "lost"
)

// Terminal reports whether the job has ended. A lost job has not: the wait cannot tell.
func (s JobState) Terminal() bool {
	return s == JobSucceeded || s == JobFailed || s == JobCanceled || s == JobDied || s == JobStale || s == JobTimedOut || s == JobDiskFull
}

// RemoteHasHost reports whether a git remote names a machine: a URL with a scheme other than file and a host, or a user@host:path address. A local path or a file URL names none.
// A text that starts with `-` is an option, and a text with `::` is a git transport helper that runs a command, so neither names a machine.
func RemoteHasHost(remote string) bool {
	if strings.HasPrefix(remote, "-") || strings.Contains(remote, "::") {
		return false
	}

	if strings.Contains(remote, "://") {
		parsed, err := url.Parse(remote)

		return err == nil && parsed.Scheme != "file" && parsed.Hostname() != ""
	}

	address, _, found := strings.Cut(remote, ":")
	_, machine, hasUser := strings.Cut(address, "@")

	if hasUser {
		address = machine
	}

	return found && address != "" && !strings.ContainsAny(address, "/\\")
}

// HostUnit is one job that runs on a build host.
type HostUnit struct {
	Unit string
	// Canceled is true for a job that beehest canceled.
	Canceled bool
}

// HostWait is one job that waits on a build host.
type HostWait struct {
	Unit string
	// Key is the job key of the call that submitted the job, or empty.
	Key string
	// For holds the words that say what the job waits for.
	For []string
}

// SplitWaited takes the wait of a job that reached `host.max_run` out of the error of its wait: the job has a result then, and the text goes with it.
// It gives back every other error as it is, with no text.
func SplitWaited(err error) (string, error) {
	var waited *WaitedError
	if errors.As(err, &waited) {
		return waited.Error(), nil
	}

	return "", err
}

// WaitedError is the end of a job that reached `host.max_run` while it waited on its host.
type WaitedError struct {
	// Wait says what the job waited for.
	Wait string
}

func (e *WaitedError) Error() string {
	return "the job reached `host.max_run` while it waited. At the last read it " + e.Wait
}
