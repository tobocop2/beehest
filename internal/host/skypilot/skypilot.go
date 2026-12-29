// Package skypilot is the host provider that creates a machine with the sky command and runs each job on it as one job in the sky job queue of the cluster.
// It runs the sky and ssh command lines through proc.Runner. It links no cloud library and opens no listener of its own.
// The SkyPilot CLI starts its own local API server; only a project that selects this provider gets it.
package skypilot

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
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

// defaultPoll is the time between two reads of the sky queue while a job runs.
const defaultPoll = 10 * time.Second

const runLimitKey = "gcp.managed_instance_group.run_duration="

// noLoginWord stops the copy of the Google logins of the user to a host on Google Cloud: the host gets the service account of SkyPilot.
const noLoginWord = "gcp.remote_identity=SERVICE_ACCOUNT"

// The set-up runs in a new bash, so that `timeout` can end it with its children. The new bash is interactive, so it reads ~/.bashrc as the shell of SkyPilot does.
// shellStart: without `set +m`, an interactive bash gives each command its own process group, which the time limit does not kill.
// SkyPilot runs the set-up with no terminal. With one, the new bash leaves the process group of `timeout` and the limit misses the children of the set-up.
const (
	shellStart = "set +m"
	setupMark  = "BEEHEST_SETUP"
)

// The bounds of `host.skypilot.disk_size_gb`, and the mode of the task file: only its owner reads it.
const (
	minDiskGB    = 10
	maxDiskGB    = 65536
	taskFileMode = 0o600
)

var wordPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Host is a SkyPilot cluster. SkyPilot creates and deletes the cluster and runs its jobs; the sky job queue is the only record of a job.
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
	// nonce makes the name of an unkeyed job.
	nonce func() string
	// launcher runs `sky launch`, which lasts as long as the set-up. Every other call runs on sky.
	launcher proc.Runner
	// startLocks is the folder of the start locks. Empty takes no lock.
	startLocks string
	// engine waits for the jobs of the cluster.
	engine *jobwait.Engine
	clock  jobwait.Clock
	log    *slog.Logger // gets the warnings of the bank; nil writes none
}

// Option sets a part of a host that the project file does not hold.
type Option func(*Host)

// checkout is the project that the set-up of a new cluster clones: its name, the branch and the clone URL.
type checkout struct{ project, branch, url string }

// WithLaunchRunner sets the command line of `sky launch`, whose time limit covers the set-up. The default is the command line of every other call.
func WithLaunchRunner(sky proc.Runner) Option { return func(h *Host) { h.launcher = sky } }

// WithClock sets the clock of the wait for a job. The default polls every ten seconds on the wall clock.
func WithClock(clock jobwait.Clock) Option { return func(h *Host) { h.clock = clock } }

// WithLogger sets the log that gets a warning when a commit goes away during a bank.
func WithLogger(log *slog.Logger) Option { return func(h *Host) { h.log = log } }

// WithNonce sets the source of the nonce in the name of an unkeyed job. The default is a random text.
func WithNonce(nonce func() string) Option { return func(h *Host) { h.nonce = nonce } }

// WithCheckout gives the host the project that `host.setup_command` runs in: a clone of url at branch, in a folder named project.
func WithCheckout(project, branch, url string) Option {
	return func(h *Host) { h.checkout = checkout{project: project, branch: branch, url: url} }
}

// New returns a host for the cluster. sky is the sky command line. ssh is the ssh command line: the first argument of a call is a cluster name, as SkyPilot writes one ssh config entry for each cluster.
// Up is the first call and Down the last. A setting that cannot reach the sky command line safely is refused.
func New(cluster string, config model.HostConfig, sky, ssh proc.Runner, options ...Option) (*Host, error) {
	values := decodeBlock(config.Block)

	sizes, err := checked(cluster, config, values)
	if err != nil {
		return nil, err
	}

	h := &Host{
		cluster: cluster, config: config, values: values, sizes: sizes, sky: sky, launcher: sky, link: link.New(cluster, ssh), write: os.WriteFile,
		nonce: rand.Text, clock: jobwait.Clock{Poll: defaultPoll, Now: time.Now, Sleep: proc.Sleep},
	}

	if err = h.apply(options); err != nil {
		return nil, err
	}

	h.engine = h.newEngine()

	return h, nil
}

// checked refuses a config that the host cannot use, and returns the table of its sizes.
func checked(cluster string, config model.HostConfig, values block) (sizeTable, error) {
	if err := checkConfig(cluster, config, values); err != nil {
		return nil, err
	}

	return parseSizes(values)
}

// newEngine returns the wait of the host over its sky job queue. A sky job holds no slot, so the engine has no release.
func (h *Host) newEngine() *jobwait.Engine {
	return jobwait.New(scheduler{h}, nil, nil, h.clock, jobwait.ScopedBank(h.bankAfterJob, h.bankFolder), time.Duration(h.config.StaleMinutes)*time.Minute,
		jobwait.Limits{LostAfter: h.config.LostAfter, StopLimit: h.config.StopLimit}, nil)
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
// A host that can be on Google Cloud passes `gcp.remote_identity=SERVICE_ACCOUNT`, so no Google login of the user is copied to it. A value on the command line wins over the SkyPilot config files.
// The set-up command runs under the run limit, because SkyPilot counts a host in set-up as busy and never deletes it as idle.
// A start that fails deletes the cluster, only when SkyPilot listed no cluster of that name before the start.
// A start is refused when SkyPilot lists another cluster that has one name with this one on a cloud.
// Up never passes `--wait-for none`: the default mode counts jobs, so a job in the sky queue keeps the cluster up until it ends.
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

	return h.underStartLock(ctx, func() error { return h.launchOrDelete(ctx, args) })
}

// launch runs `sky launch` and then proves that the head node has flock.
func (h *Host) launch(ctx context.Context, args []string) error {
	if _, err := link.Run(ctx, h.launcher, "sky launch", args); err != nil {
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

	if cloud := h.values.cloud; cloud == "" || strings.EqualFold(cloud, "gcp") {
		args = append(args, "--config", noLoginWord)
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
// The whole script runs under `host.max_run`: a script that hangs ends with exit 124, so SkyPilot counts the host as idle and deletes it.
// The new bash reads the script from a here-document on descriptor 3, so the text of the command is in no argument list.
func (h *Host) setupScript() string {
	lines := []string{
		shellStart,
		"set -e",
		`mkdir -p "$HOME/beehest-setup"`,
		`cd "$HOME/beehest-setup"`,
		"git clone --branch " + model.ShellQuote(h.checkout.branch) + " " + model.ShellQuote(h.checkout.url) + " " + model.ShellQuote(h.checkout.project),
		"cd " + model.ShellQuote(h.checkout.project),
		h.config.SetupCommand,
	}

	body := strings.Join(lines, "\n")
	mark := endMark(body)

	return fmt.Sprintf("timeout -k %d %d bash -i /dev/fd/3 3<<'%s'\n%s\n%s", killAfterSeconds, h.config.RunLimitSeconds(), mark, body, mark)
}

// endMark returns a line that is not in body, to end the here-document that holds it.
func endMark(body string) string {
	lines := strings.Split(body, "\n")

	mark := setupMark
	for slices.Contains(lines, mark) {
		mark += "_"
	}

	return mark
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

	return h.readings(ctx)
}

// skyStatus runs `sky status -r -o json` with the cluster name. Without a name, SkyPilot lists only the clusters of the current user, so a live cluster of another user is missing from the list.
func (h *Host) skyStatus(ctx context.Context) (string, error) {
	return link.Run(ctx, h.sky, "sky status", []string{"status", "-r", "-o", jsonFormat, h.cluster})
}

// Remaining lists the cluster that SkyPilot still holds under the name of this host, in any state. It reads the answer of the call that Status runs.
// It lists no boot disk: see docs/design/hosts.md.
func (h *Host) Remaining(ctx context.Context) ([]model.Remnant, error) {
	out, err := h.skyStatus(ctx)
	if err != nil {
		return nil, err
	}

	records, err := decodeClusters(out)
	if err != nil {
		return nil, err
	}

	return clusterRemnants(records, h.cluster), nil
}

// Down deletes the cluster. A caller stops a host with host.Teardown, which banks the work first.
func (h *Host) Down(ctx context.Context) error {
	_, err := link.Run(ctx, h.sky, "sky down", []string{"down", "-y", h.cluster})

	return err
}

// clusterProof reads the cluster. It returns the proof of the cluster state and false, or the launch hash of the cluster and true when only the queue can tell.
func (h *Host) clusterProof(ctx context.Context, id model.JobID) (string, model.LostProof, bool) {
	out, err := h.skyStatus(ctx)

	var records []clusterRecord
	if err == nil {
		records, err = decodeClusters(out)
	}

	switch {
	case err != nil:
		return "", h.unproven(id, "the state cannot be read", err), false
	case len(records) == 0:
		return "", model.LostProof{Kind: model.LostGone, Note: fmt.Sprintf("cluster %s: SkyPilot answers an empty list for that name, so job %s ended with it", h.cluster, id)}, false
	}

	return h.listedHash(id, out, records)
}

// listedHash reads a non-empty answer of the named call: the launch hash of the cluster, when the cluster is listed and up.
func (h *Host) listedHash(id model.JobID, out string, records []clusterRecord) (string, model.LostProof, bool) {
	if proof, ask := h.listedProof(id, out); !ask {
		return "", proof, false
	}

	hash, err := h.hashIn(records)
	if err != nil {
		return "", h.unproven(id, "the launch of the cluster cannot be read", err), false
	}

	return hash, model.LostProof{}, true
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

// Teardown banks the work of the head node to `host.private_remote` and then deletes the cluster. It is host.Teardown with git and find on the head node.
// A head node with unbanked work, or one whose work cannot be read, stays up, and the error says why.
func (h *Host) Teardown(ctx context.Context) error {
	return host.Teardown(ctx, h, h.link.Runner("git"), h.link.Runner("find"), h.config.PrivateRemote, host.WithRepoBudget(h.config.BankBudget))
}
