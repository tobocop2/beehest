package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
)

var errNoTeardown = errors.New("the host of the project cannot bank its work and stop. Use a host provider that has a teardown")

// bankingHost is a host that banks its work and then stops. A provider that has no way to run git and find on its machine does not have it.
type bankingHost interface {
	Teardown(ctx context.Context) error
}

// hostStop starts and stops the build host of a project for the host_up and host_teardown builtins.
// On a stop the provider banks the work first and keeps the host up when it cannot.
type hostStop struct {
	programs program.Programs
	// credentials checks that the project declares a build host with credentials = "none" and that each such cluster passes the credential check.
	credentials func(ctx context.Context, project string) error
	// block is the host block of a cluster that the project declares, or nil when it has none.
	block func(project, cluster string) *model.HostConfig
}

// CheckCredentials returns nil only when the project declares a build host with credentials = "none" and each such cluster passes the credential check. It connects to no host.
func (s hostStop) CheckCredentials(ctx context.Context, project string) error {
	return s.credentials(ctx, project)
}

// Up launches the host of the project when it is absent, and reports started. A host that is up is left alone (started is false).
// Any other state is refused with its name, because a launch over a host in a state that beehest does not know could replace work.
// A project with no host block has nothing to start: started is false and there is no error.
// cluster is the host that the run chose. An empty one gives the build host of the project, and a cluster that the project does not declare is refused
// before any host is built. chosen is the cluster that the call used.
// waiting counts the gates that wait or run on a cluster. Up reads it for the cluster only when it starts a host whose project gives it a size table.
func (s hostStop) Up(ctx context.Context, project, cluster string, waiting func(cluster string) (int, error)) (started bool, chosen string, err error) {
	chosen, err = s.programs.Resolve(project, cluster)
	if err != nil {
		return false, "", err
	}

	h, err := s.programs.Hosts(project, chosen)
	if errors.Is(err, errNoHost) {
		return false, chosen, nil
	}

	if err != nil {
		return false, "", err
	}

	started, err = launchWhenAbsent(ctx, h, project, func() (int, error) { return waiting(chosen) })

	return started, chosen, err
}

// givenMachine is a host whose machine the owner provides, so beehest cannot start it. Such a host that does not answer is unreachable, not absent.
type givenMachine interface {
	MachineGiven() bool
}

// Absent says whether the host of the cluster is absent. It reads the state and starts nothing. A project with no host block, and a host in any other state, give false.
// A read that fails, and a read of a host with a given machine that does not answer, end in host.ErrDiskRead, the known error that the refusal of a job at its submit gives.
func (s hostStop) Absent(ctx context.Context, project, cluster string) (bool, error) {
	chosen, err := s.programs.Resolve(project, cluster)
	if err != nil {
		return false, err
	}

	h, err := s.programs.Hosts(project, chosen)
	if errors.Is(err, errNoHost) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	return readAbsent(ctx, h, project)
}

// readAbsent reads the state of the host and says whether it is absent. A host with a given machine that reads absent does not answer, so the read fails.
func readAbsent(ctx context.Context, h host.Host, project string) (bool, error) {
	status, err := h.Status(ctx)
	if err != nil {
		return false, fmt.Errorf("project %s: read the host before the start: %w: %w", project, err, host.ErrDiskRead)
	}

	// Only a provider that gives its machine has the method, so the assertion tells the two kinds of host apart.
	if given, ok := h.(givenMachine); ok && given.MachineGiven() && status.State == model.HostAbsent {
		return false, fmt.Errorf("project %s: read the host before the start: the machine does not answer: %w", project, host.ErrDiskRead)
	}

	return status.State == model.HostAbsent, nil
}

// Sized says whether the project gives the cluster a size table (`instance_sizes`). It builds the host and calls nothing on it. A project with no host block gives false.
func (s hostStop) Sized(project, cluster string) (bool, error) {
	found, err := s.sizedHostOf(project, cluster)

	return found.host != nil, err
}

// sizedFound is the host of a cluster that has a size table, and the cluster that the call used. The host is nil for a project with no host block and for a host with no size table.
type sizedFound struct {
	host    host.Host
	cluster string
}

// sizedHostOf builds the host of the cluster and keeps it only when the project gives it a size table.
func (s hostStop) sizedHostOf(project, cluster string) (sizedFound, error) {
	chosen, err := s.programs.Resolve(project, cluster)
	if err != nil {
		return sizedFound{}, err
	}

	h, err := s.programs.Hosts(project, chosen)
	if errors.Is(err, errNoHost) {
		return sizedFound{cluster: chosen}, nil
	}

	if err != nil {
		return sizedFound{}, err
	}

	if !hasSizeTable(h) {
		return sizedFound{cluster: chosen}, nil
	}

	return sizedFound{host: h, cluster: chosen}, nil
}

// Defer says whether host_up leaves the cluster for the first gate: the project gives it a size table and the host is absent.
// A host that is up, or in another state, is left to Up, which keeps it or refuses it by name.
func (s hostStop) Defer(ctx context.Context, project, cluster string) (deferred bool, chosen string, err error) {
	found, err := s.sizedHostOf(project, cluster)
	if found.host == nil || err != nil {
		return false, found.cluster, err
	}

	status, err := found.host.Status(ctx)
	if err != nil {
		return false, "", fmt.Errorf("project %s: read the host before the start: %w", project, err)
	}

	return status.State == model.HostAbsent, found.cluster, nil
}

// launchWhenAbsent reads the state of the host and launches it only when it is absent.
func launchWhenAbsent(ctx context.Context, h host.Host, project string, waiting func() (int, error)) (bool, error) {
	status, err := h.Status(ctx)
	if err != nil {
		return false, fmt.Errorf("project %s: read the host before the start: %w", project, err)
	}

	return launchIfAbsent(ctx, h, project, status.State, waiting)
}

// sizedHost is a host that can start at the size for a queue length, and says whether its project gives it a size table.
type sizedHost interface {
	UpQueued(ctx context.Context, queued int) error
	HasSizeTable() bool
}

// hasSizeTable says whether the project gives the host a size table. A host with one type, or none, has no size table.
func hasSizeTable(h host.Host) bool {
	sized, ok := h.(sizedHost)

	return ok && sized.HasSizeTable()
}

// start launches the host. A host with a size table gets the queue length first.
func start(ctx context.Context, h host.Host, waiting func() (int, error)) error {
	sized, ok := h.(sizedHost)
	if !ok || !sized.HasSizeTable() {
		return h.Up(ctx)
	}

	queued, err := waiting()
	if err != nil {
		return fmt.Errorf("read the gates that wait for the host: %w", err)
	}

	return sized.UpQueued(ctx, queued)
}

// launchIfAbsent launches the host only in the state absent. It leaves a host that is up alone and refuses every other state by name.
func launchIfAbsent(ctx context.Context, h host.Host, project string, state model.HostState, waiting func() (int, error)) (bool, error) {
	switch {
	case state == model.HostUp:
		return false, nil
	case state != model.HostAbsent:
		return false, fmt.Errorf("project %s: %w: the host is %q. Stop it or wait until it is up, then run again", project, model.ErrHostState, string(state))
	}

	if err := host.AuditFailedUp(ctx, h, start(ctx, h, waiting)); err != nil {
		return false, err
	}

	return true, nil
}

// Teardown stops the host of the project. A project with no host block, or a provider with no teardown, is an error.
func (s hostStop) Teardown(ctx context.Context, project, cluster string) error {
	chosen, err := s.programs.Resolve(project, cluster)
	if err != nil {
		return err
	}

	h, err := s.programs.Hosts(project, chosen)
	if errors.Is(err, errNoHost) {
		return fmt.Errorf("project %s has no host, so there is no host to stop", project)
	}

	if err != nil {
		return err
	}

	banking, ok := h.(bankingHost)
	if !ok {
		return fmt.Errorf("project %s: %w", project, errNoTeardown)
	}

	return banking.Teardown(ctx)
}

// Candidates reads each cluster once for the placement of a gate. The limits of a candidate are those of its own host block. A project with no host block has no host that takes a job.
// A host that cannot be built keeps the reason.
func (s hostStop) Candidates(ctx context.Context, project string, clusters []string) []host.Candidate {
	asked := make([]host.Asked, len(clusters))
	for i, cluster := range clusters {
		asked[i] = s.asked(project, cluster)
	}

	return host.ReadCandidates(ctx, asked, host.ReadTimeout)
}

// StartCleanup starts the cleanup command of the cluster within the time of one read, and does not wait for the command.
func (s hostStop) StartCleanup(ctx context.Context, project, cluster string) error {
	chosen, err := s.programs.Resolve(project, cluster)
	if err != nil {
		return err
	}

	h, err := s.programs.Hosts(project, chosen)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, host.ReadTimeout)
	defer cancel()

	return host.StartCleanup(ctx, h)
}

// asked is the host of the cluster with its limits.
func (s hostStop) asked(project, cluster string) host.Asked {
	asked := host.Asked{Name: cluster}

	chosen, err := s.programs.Resolve(project, cluster)
	if err != nil {
		asked.Err = err

		return asked
	}

	asked.Host, err = s.programs.Hosts(project, chosen)
	if err != nil && !errors.Is(err, errNoHost) {
		asked.Err = err
	}

	if block := s.block(project, chosen); block != nil {
		asked.Limits = admissionOf(block)
	}

	return asked
}

// blocksOf gives the host block of a cluster of a project, or nil when the config holds none.
func blocksOf(projects map[string]config.Project) func(project, cluster string) *model.HostConfig {
	return func(project, cluster string) *model.HostConfig { return projects[project].HostOf(cluster) }
}

// LostProof stops the job of a gate whose wait ended as lost, on the cluster that the job ran on, and reads whether it can no longer run.
// It gets the host as Teardown does, and asks the provider. A project with no host block has no job that can run: no proof and no error.
func (s hostStop) LostProof(ctx context.Context, project, cluster, job string) (model.LostProof, error) {
	chosen, err := s.programs.Resolve(project, cluster)
	if err != nil {
		return model.LostProof{}, err
	}

	h, err := s.programs.Hosts(project, chosen)
	if errors.Is(err, errNoHost) {
		return model.LostProof{Note: fmt.Sprintf("project %s has no host, so it has no host job", project)}, nil
	}

	if err != nil {
		return model.LostProof{}, err
	}

	return h.LostProof(ctx, model.JobID(job))
}
