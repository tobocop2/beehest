// Package skypilot is the host provider that creates a machine with the sky command and queues jobs on it with the queue that its caller passes to New.
// It runs the sky and ssh command lines through proc.Runner. It links no cloud library and opens no listener of its own.
// The SkyPilot CLI starts its own local API server; only a project that selects this provider gets it.
package skypilot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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

// Name is the name the SkyPilot host provider is chosen by.
const Name model.HostProvider = "skypilot"

// ErrConfig is returned by New for a cluster name or a setting that the sky command line cannot take.
var ErrConfig = errors.New("invalid SkyPilot host setting")

const runLimitKey = "gcp.managed_instance_group.run_duration="

// The bounds of `host.skypilot.disk_size_gb`, and the mode of the task file: only its owner reads it.
const (
	minDiskGB    = 10
	maxDiskGB    = 65536
	taskFileMode = 0o600
)

var wordPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Slot is what the queue does to keep the cluster busy while a job holds its work.
// Hold runs after the job is queued. Release runs when the work of the job is banked.
type Slot interface {
	Hold(ctx context.Context, job jobwait.Job) error
	Release(ctx context.Context, job jobwait.Job) error
}

// Queue is the job half of the cluster host: the queue that runs the jobs on the head node.
type Queue interface {
	Readings(ctx context.Context) (model.HostStatus, error)
	Submit(ctx context.Context, spec model.JobSpec) (model.JobID, error)
	Wait(ctx context.Context, id model.JobID) (model.JobState, error)
	Cancel(ctx context.Context, id model.JobID) error
	LostProof(ctx context.Context, id model.JobID) (model.LostProof, error)
	WorkRoot(ctx context.Context) (string, error)
	Log(ctx context.Context, id model.JobID) (string, error)
	Drain(ctx context.Context) error
	Resume(ctx context.Context) error
}

// QueueBuilder builds the queue over the link, with the slot that keeps the cluster busy.
type QueueBuilder func(l *link.Link, config model.HostConfig, slot Slot) Queue

// Host is a SkyPilot cluster with a job queue on its head node. SkyPilot creates and deletes the cluster; the queue runs the jobs.
type Host struct {
	cluster  string
	config   model.HostConfig
	values   block
	sizes    sizeTable
	sky      proc.Runner
	link     *link.Link
	checkout checkout
	// write writes the task file of a launch.
	write func(path string, data []byte, perm os.FileMode) error
	Queue
}

// Option sets a part of a host that the project file does not hold.
type Option func(*Host)

// checkout is the project that the set-up of a new cluster clones: its name, the branch and the clone URL.
type checkout struct{ project, branch, url string }

// WithCheckout gives the host the project that `host.setup_command` runs in: a clone of url at branch, in a folder named project.
func WithCheckout(project, branch, url string) Option {
	return func(h *Host) { h.checkout = checkout{project: project, branch: branch, url: url} }
}

// New returns a host for the cluster. sky is the sky command line. ssh is the ssh command line: the first argument of a call is a cluster name, as SkyPilot writes one ssh config entry for each cluster.
// queue builds the job queue over the link. Up is the first call and Down the last. A setting that cannot reach the sky command line safely is refused.
func New(cluster string, config model.HostConfig, sky, ssh proc.Runner, queue QueueBuilder, options ...Option) (*Host, error) {
	values := decodeBlock(config.Block)

	if err := checkConfig(cluster, config, values); err != nil {
		return nil, err
	}

	sizes, err := parseSizes(values)
	if err != nil {
		return nil, err
	}

	h := &Host{cluster: cluster, config: config, values: values, sizes: sizes, sky: sky, link: link.New(cluster, ssh), write: os.WriteFile}

	if err = h.apply(options); err != nil {
		return nil, err
	}

	h.Queue = queue(h.link, config, slot{h})

	return h, nil
}

// apply sets the options. A set-up command needs a checkout to run in.
func (h *Host) apply(options []Option) error {
	for _, option := range options {
		option(h)
	}

	if h.config.SetupCommand != "" && slices.Contains([]string{h.checkout.project, h.checkout.branch, h.checkout.url}, "") {
		return fmt.Errorf("%w: `host.setup_command` needs the project name, the base branch and the clone URL: give all three, or remove the key", ErrConfig)
	}

	return nil
}

func checkConfig(cluster string, config model.HostConfig, values block) error {
	words := map[string]string{
		"cluster name": cluster, "host.skypilot.cloud": values.cloud,
		"host.skypilot.region": values.region, "host.skypilot.instance_type": values.instanceType,
	}

	for name, value := range words {
		if value != "" && !wordPattern.MatchString(value) {
			return fmt.Errorf("%w: %s %q must be letters, digits, dots, dashes and underscores", ErrConfig, name, value)
		}
	}

	return checkRequired(cluster, config, values)
}

func checkRequired(cluster string, config model.HostConfig, values block) error {
	switch {
	case cluster == "":
		return fmt.Errorf("%w: the project names no cluster in `build_host`", ErrConfig)
	case values.region != "" && values.cloud == "":
		return fmt.Errorf("%w: `host.skypilot.region` needs `host.skypilot.cloud`", ErrConfig)
	case config.IdleMinutes <= 0:
		return fmt.Errorf("%w: `host.idle_minutes` must be above zero", ErrConfig)
	case config.MaxRun < time.Second:
		return fmt.Errorf("%w: `host.max_run` must be at least one second", ErrConfig)
	case values.diskSized && (values.diskSizeGB < minDiskGB || values.diskSizeGB > maxDiskGB):
		return fmt.Errorf("%w: `host.skypilot.disk_size_gb` must be a whole number from %d to %d", ErrConfig, minDiskGB, maxDiskGB)
	}

	return nil
}

// Up creates the cluster. The cluster deletes itself after idle_minutes without a job. The run limit goes in as the SkyPilot setting for the lifetime of an instance.
// SkyPilot documents that setting for GPU requests only, so a CPU host may ignore it. The approved GCP trial checks that the instance carries the limit.
// A spot host passes `--use-spot` and no run limit setting. `disk_size_gb` passes `--disk-size`. `host.setup_command` goes to a task file that SkyPilot runs once, when it creates the cluster.
// Up never passes `--wait-for none`: the default mode counts jobs, and the slot job of Submit relies on it.
func (h *Host) Up(ctx context.Context) error {
	return h.UpQueued(ctx, 0)
}

// HasSizeTable says whether the project gives the host an `instance_sizes` table. `instance_type` alone, or no size key, gives false.
func (h *Host) HasSizeTable() bool {
	return h.values.instanceSizes != ""
}

// UpQueued is Up with the size that the size table gives for queued waiting jobs. A cluster that runs keeps its size: the caller starts only an absent host.
func (h *Host) UpQueued(ctx context.Context, queued int) error {
	args := h.launchArgs(queued)

	task, err := h.taskFile()
	if err != nil {
		return err
	}

	if task != "" {
		defer func() { _ = os.RemoveAll(filepath.Dir(task)) }()

		args = append(args, task)
	}

	if _, err = link.Run(ctx, h.sky, "sky launch", args); err != nil {
		return err
	}

	return h.link.CheckFlock(ctx)
}

// launchArgs returns the words of the sky launch call, without a task file.
func (h *Host) launchArgs(queued int) []string {
	args := []string{"launch", "-y", "-c", h.cluster, "--down", "-i", strconv.Itoa(h.config.IdleMinutes)}

	// SkyPilot refuses a spot instance in the instance group that the run limit makes, so a spot host has no run limit key. The queue still ends each job at the run limit.
	if !h.values.spot {
		args = append(args, "--config", runLimitKey+strconv.FormatInt(h.config.RunLimitSeconds(), 10))
	}

	if infra := h.infra(); infra != "" {
		args = append(args, "--infra", infra)
	}

	if size := h.sizes.typeFor(queued); size != "" {
		args = append(args, "-t", size)
	}

	return append(args, h.machineArgs()...)
}

// machineArgs returns the words of the sky launch call for the spot and disk keys.
func (h *Host) machineArgs() []string {
	var args []string

	if h.values.spot {
		args = append(args, "--use-spot")
	}

	if h.values.diskSized {
		args = append(args, "--disk-size", strconv.Itoa(h.values.diskSizeGB))
	}

	return args
}

// taskFile writes the task file that carries `host.setup_command` and returns its path, or "" when the project has no set-up.
// The caller deletes the folder of the file. SkyPilot reads the `setup` field of a task file once, when it creates the cluster.
func (h *Host) taskFile() (string, error) {
	if h.config.SetupCommand == "" {
		return "", nil
	}

	dir, err := os.MkdirTemp("", "beehest-sky-")
	if err != nil {
		return "", fmt.Errorf("write the SkyPilot task file: %w", err)
	}

	// A Go quoted string is a YAML double-quoted scalar, so the command needs no other YAML quoting.
	data := "setup: " + strconv.Quote(h.setupScript()) + "\n"

	path := filepath.Join(dir, "setup.yaml")
	if err = h.write(path, []byte(data), taskFileMode); err != nil {
		_ = os.RemoveAll(dir)

		return "", fmt.Errorf("write the SkyPilot task file: %w", err)
	}

	return path, nil
}

// setupScript clones the project at its base branch into ~/beehest-setup and runs `host.setup_command` there. It stops at the first failed line.
func (h *Host) setupScript() string {
	lines := []string{
		"set -e",
		`mkdir -p "$HOME/beehest-setup"`,
		`cd "$HOME/beehest-setup"`,
		"git clone --branch " + model.ShellQuote(h.checkout.branch) + " " + model.ShellQuote(h.checkout.url) + " " + model.ShellQuote(h.checkout.project),
		"cd " + model.ShellQuote(h.checkout.project),
		h.config.SetupCommand,
	}

	return strings.Join(lines, "\n")
}

func (h *Host) infra() string {
	cloud, region := h.values.cloud, h.values.region
	if region == "" {
		return cloud
	}

	return cloud + "/" + region
}

// Status reports whether the cluster exists, whether the queue drains its nodes, and its free disk space.
// A cluster that is in the list but not up, and any answer that beehest does not recognize, is an error.
func (h *Host) Status(ctx context.Context) (model.HostStatus, error) {
	out, err := h.skyStatus(ctx)
	if err != nil {
		return model.HostStatus{}, err
	}

	exists, err := parseCluster(out, h.cluster)
	if err != nil {
		return model.HostStatus{}, err
	}

	if !exists {
		return model.HostStatus{State: model.HostAbsent}, nil
	}

	return h.Readings(ctx)
}

// skyStatus runs `sky status -r -o json` with the cluster name. Without a name, SkyPilot lists only the clusters of the current user, so a live cluster of another user is missing from the list.
func (h *Host) skyStatus(ctx context.Context) (string, error) {
	return link.Run(ctx, h.sky, "sky status", []string{"status", "-r", "-o", "json", h.cluster})
}

// Down deletes the cluster. A caller stops a host with host.Teardown, which banks the work first.
func (h *Host) Down(ctx context.Context) error {
	_, err := link.Run(ctx, h.sky, "sky down", []string{"down", "-y", h.cluster})

	return err
}

// LostProof reads the cluster with `sky status -r`, named, before it asks the queue. An empty answer to the named call is the proof that the job no longer runs (LostGone).
// A cluster that is up is no proof by itself, so the queue on the head node gives the proof, as the Slurm host does. A call that fails, an answer that is not recognized,
// an answer that lists other clusters and not this one, and a cluster that is not up (starting or stopped) are no proof, and the note says which; the queue is not asked then.
func (h *Host) LostProof(ctx context.Context, id model.JobID) (model.LostProof, error) {
	if proof, ask := h.clusterProof(ctx, id); !ask {
		return proof, nil
	}

	return h.Queue.LostProof(ctx, id)
}

// clusterProof reads the cluster. It returns the proof of the cluster state and false, or an empty proof and true when only the queue can tell.
func (h *Host) clusterProof(ctx context.Context, id model.JobID) (model.LostProof, bool) {
	out, err := h.skyStatus(ctx)
	if err != nil {
		return h.unproven(id, "the state cannot be read", err), false
	}

	records, err := decodeClusters(out)
	if err != nil {
		return h.unproven(id, "the state cannot be read", err), false
	}

	if len(records) == 0 {
		return model.LostProof{Kind: model.LostGone, Note: fmt.Sprintf("cluster %s: SkyPilot answers an empty list for that name, so job %s ended with it", h.cluster, id)}, false
	}

	return h.listedProof(id, out)
}

// listedProof reads a non-empty answer of the named call. Only a cluster that is listed and up leaves the proof to the queue.
func (h *Host) listedProof(id model.JobID, out string) (model.LostProof, bool) {
	found, err := parseCluster(out, h.cluster)

	switch {
	case err != nil:
		return h.unproven(id, "the cluster is not up", err), false
	case !found:
		return h.unproven(id, "the answer lists other clusters and not this one", nil), false
	}

	return model.LostProof{}, true
}

// unproven is the proof of a read that proves nothing: the note says why and that the job may still run.
func (h *Host) unproven(id model.JobID, why string, err error) model.LostProof {
	note := fmt.Sprintf("cluster %s: %s, so job %s may still run", h.cluster, why, id)
	if err != nil {
		note += fmt.Sprintf(" (%v)", err)
	}

	return model.LostProof{Note: note}
}

// Teardown banks the work of the head node to `host.private_remote` and then deletes the cluster. It is host.Teardown with git and find on the head node.
// A head node with unbanked work, or one whose work cannot be read, stays up, and the error says why.
func (h *Host) Teardown(ctx context.Context) error {
	return host.Teardown(ctx, h, h.link.Runner("git"), h.link.Runner("find"), h.config.PrivateRemote, host.WithRepoBudget(h.config.BankBudget))
}

// slot is the part of SkyPilot that the queue calls. SkyPilot counts only its own job queue as work, so Hold starts a SkyPilot job
// (`sky exec -d`) that holds the cluster until Release writes the bank marker, for at most max_run.
type slot struct{ h *Host }

// Hold starts the SkyPilot job that keeps the cluster busy.
func (s slot) Hold(ctx context.Context, job jobwait.Job) error {
	_, err := link.Run(ctx, s.h.sky, "sky exec", []string{"exec", s.h.cluster, "-d", slotCommand(s.h.config, s.markerName(job))})

	return err
}

// Release writes the marker that ends the slot job.
func (s slot) Release(ctx context.Context, job jobwait.Job) error {
	marker := s.markerName(job)
	_, err := s.h.link.Remote(ctx, "touch", "touch", marker)

	return err
}

// markerName is the name of the file in the login folder that ends the slot job of a job. It holds the nonce made for the Submit,
// so a job id that the queue uses again never matches the marker of an earlier job.
func (s slot) markerName(job jobwait.Job) string {
	return ".beehest-banked-" + s.h.cluster + "-" + job.Key()
}

// slotCommand is the command of the SkyPilot job that keeps the cluster busy until the marker exists.
func slotCommand(config model.HostConfig, marker string) string {
	return fmt.Sprintf("cd ~ && timeout %d sh -c 'until test -e %s; do sleep 5; done'", config.RunLimitSeconds(), marker)
}
