package flow

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// hostKeeper starts and stops the build host of a project. The host package owns the order of a stop: scan, bank, then stop.
// A host that cannot bank its work stays up, and Teardown returns the reason.
// For a machine or a cluster that the owner provides (the providers ssh and slurm), Teardown banks the work and leaves the machine up: beehest never deletes it.
// Up launches the host when it is absent. started is true only for a host that this call launched: a host that was up, and a project with no host, give false.
// cluster names one build host of the project. An empty cluster means the build host of the project, and Up returns the cluster it used.
// A cluster that the project file does not declare is an error.
type hostKeeper interface {
	// waiting counts the gates that wait or run on a cluster. Up calls it, for the cluster it chose, only when it starts a host whose size follows the queue.
	Up(ctx context.Context, project, cluster string, waiting func(cluster string) (int, error)) (started bool, chosen string, err error)
	// Sized says whether the project file gives cluster a size table. It reads the project file only and calls no host. A project with no host gives false.
	Sized(project, cluster string) (bool, error)
	// Absent says whether the host of cluster is absent now. It reads the state of the host and starts nothing. A project with no host, and a host in any other state, give false.
	// A host that cannot be read gives the error.
	Absent(ctx context.Context, project, cluster string) (bool, error)
	// Defer says whether host_up leaves cluster for the first gate: the project file gives it a size table and the host is absent. chosen is the cluster that the call used.
	Defer(ctx context.Context, project, cluster string) (deferred bool, chosen string, err error)
	Teardown(ctx context.Context, project, cluster string) error
	// LostProof stops the host job of a gate whose wait ended as lost, on the cluster that the job ran on, then reads whether the job can no longer run.
	// It never waits for the job and never banks. It is safe to call again. A project with no host gives no proof and no error.
	LostProof(ctx context.Context, project, cluster, job string) (model.LostProof, error)
	// Candidates reads each cluster once, all at the same time, and gives one candidate for each, in the order of clusters. A cluster that cannot be read carries its error and is not ready.
	// The engine calls it only to place a gate of a project that declares more than one host.
	Candidates(ctx context.Context, project string, clusters []string) []host.Candidate
	// StartCleanup starts the cleanup command of the cluster and does not wait for it. A host with no such command, and one whose command runs or ended a short time ago, starts nothing.
	StartCleanup(ctx context.Context, project, cluster string) error
	// CheckCredentials returns nil only when the project declares a build host with credentials = "none" and each such cluster passes the credential check.
	// It reads the declared host settings and connects to no host. The engine calls it only for a foreign item, before the claim and at a later read of its pull request.
	CheckCredentials(ctx context.Context, project string) error
}

var errNoHosts = &absentError{message: "this build cannot stop a host. Use a build that sets a host keeper", step: "stop the build host"}

// hostUp launches the build host of the project when it is absent, and tells the run whether this call launched it.
// The cluster deletes itself when idle (host.idle_minutes). A project with no host, a host that is already up and a build with no host keeper
// start nothing and give started false. A host that fails to start, or that is in a state other than absent or up, ends the step with the error.
// A pass of a round whose row says that an earlier pass of the chain asked for the host gets that answer, with started false, and calls no host method.
// The result is recorded, so a replay returns the first answer and launches nothing. A replay after a crash between the launch and the record
// finds the host up and reports started false: that run then does not stop the host, and the idle watchdog deletes it.
func (s *script) hostUp(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	label, cluster, err := s.unpackHostUp(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	value, err := s.durable("host_up", label, func(ctx context.Context, _ string) (stepResult, error) { return s.upOrChained(ctx, cluster) })
	if err != nil {
		return nil, err
	}

	s.hostAsked = true

	if outputs, ok := value.(*starlarkstruct.Struct); ok {
		s.noteHost(outputs)
	}

	return value, nil
}

// unpackHostUp reads the label and the cluster of a host_up call. A run that holds a foreign item gets its pin for no cluster, and a cluster with credentials is refused.
func (s *script) unpackHostUp(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (label, cluster string, err error) {
	if err = unpack(b, args, kwargs, map[string]any{nameKeyword: &label, hostKeyword: &cluster}); err != nil {
		return "", "", err
	}

	cluster, err = s.pinned(cluster)

	return label, cluster, err
}

// noteHost keeps what the run needs from the result of host_up: whether this run launched the host, and the cluster it chose.
// A result that an older run recorded has no host field, and the cluster stays empty.
func (s *script) noteHost(outputs *starlarkstruct.Struct) {
	started, err := outputs.Attr("started")

	s.hostStarted = s.hostStarted || (err == nil && started == starlark.True)

	if chosen, err := outputs.Attr(hostKeyword); err == nil {
		if text, isText := chosen.(starlark.String); isText {
			s.hostChosen = string(text)
		}
	}
}

// upOrChained answers host_up from the row of the pass when an earlier pass of the chain asked for the host: started is false, and no host call runs.
// A round has one host, so a call that names another cluster than the row is refused. A run that is no pass, and a pass whose row holds no host, start the host as startHost does.
func (s *script) upOrChained(ctx context.Context, cluster string) (stepResult, error) {
	chained, ok, err := s.chainHost(ctx)
	if err != nil {
		return stepResult{}, err
	}

	if !ok {
		return s.startHost(ctx, cluster)
	}

	if cluster != "" && chained.Cluster != "" && cluster != chained.Cluster {
		return stepResult{}, fmt.Errorf("%w: host_up names the cluster %s, and an earlier pass of this round already uses the cluster %s. Name %s, or name no cluster", errSecondHost, cluster, chained.Cluster, chained.Cluster)
	}

	return stepResult{Outputs: upOutputs(false, chained.Cluster)}, nil
}

// errSecondHost is returned when a pass of a round names a build host other than the host of the round.
var errSecondHost = errors.New("a round has one build host")

// startHost is the recorded start of the host. The record holds the cluster that the call resolved, so a replay and host_teardown read the same choice.
func (s *script) startHost(ctx context.Context, cluster string) (stepResult, error) {
	if s.e.deps.Hosts == nil {
		return stepResult{Outputs: upOutputs(false, cluster)}, nil
	}

	deferred, chosen, err := s.e.deps.Hosts.Defer(ctx, s.in.Project, cluster)
	if err != nil {
		return stepResult{}, err
	}

	if deferred {
		return stepResult{Outputs: deferredOutputs(chosen)}, nil
	}

	started, chosen, err := s.e.deps.Hosts.Up(ctx, s.in.Project, cluster, s.e.gatesWaiting(s.in.Project, s.e.store().List))
	if err != nil {
		return stepResult{}, err
	}

	return stepResult{Outputs: upOutputs(started, chosen)}, nil
}

// gatesWaiting counts the gates that wait or run on a cluster, from the gate queue of the cluster. The count covers every project that shares the cluster:
// the partition of the queue is the cluster, not the project. The project only names the gate slot count of the cluster. No gate waits on a cluster that takes none.
func (e *Engine) gatesWaiting(project string, list lister) func(cluster string) (int, error) {
	return func(cluster string) (int, error) {
		if !e.facts(project).TakesGates(cluster) {
			return 0, nil
		}

		count, err := e.gateSlots(project, cluster)
		if err != nil {
			return 0, err
		}

		return e.gateJobs(list, count, cluster)
	}
}

// hostTeardown stops the build host of the project: it banks the work first. The output down is true when the host is released, which for the providers
// ssh and slurm means banked and not in use by beehest; the machine stays up. A host that stays up is a result, not an error: down is false and reason says why,
// so the workflow can report it. A build with no host stopper fails the call, and so does a run that was canceled.
// The host belongs to the chain of passes: this run stops it when this run launched it, or when the row of the pass says an earlier pass of the chain did.
// A run that asked for a next pass and ended with no error stops nothing, because the next pass uses the host. A host that another run launched is never stopped.
func (s *script) hostTeardown(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	label, cluster, err := teardownArgs(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	if s.e.deps.Hosts == nil {
		return nil, errNoHosts
	}

	outputs, err := s.durableFields("host_teardown", label, nil, func(ctx context.Context, _ string) (stepResult, error) { return s.stopOrRefuse(ctx, cluster) })
	if err != nil {
		return nil, err
	}

	s.noteRefusedStop(outputs, cluster)

	return starlarkstruct.FromStringDict(starlarkstruct.Default, outputs), nil
}

// teardownArgs reads the name and the cluster of a host_teardown call. It refuses the name that the engine keeps for its own stop.
func teardownArgs(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (label, cluster string, err error) {
	if err := unpack(b, args, kwargs, map[string]any{nameKeyword: &label, hostKeyword: &cluster}); err != nil {
		return "", "", err
	}

	if err := workflow.CheckTeardownName(label); err != nil {
		return "", "", fmt.Errorf("host_teardown: %w", err)
	}

	return label, cluster, nil
}

// stopOrRefuse is the recorded decision of host_teardown: refuse while the chain goes on, refuse a host that the chain did not launch, else stop the host.
func (s *script) stopOrRefuse(ctx context.Context, cluster string) (stepResult, error) {
	if s.chainGoesOn() {
		return stepResult{Outputs: teardownOutputs(false, reasonChainGoesOn)}, nil
	}

	chained, _, err := s.chainHost(ctx)
	if err != nil {
		return stepResult{}, err
	}

	if !s.hostStarted && !chained.Started {
		return stepResult{Outputs: teardownOutputs(false, reasonNotStarted)}, nil
	}

	return s.stopHost(ctx, cmp.Or(cluster, s.hostChosen, s.gateStarted, chained.Cluster))
}

// reasonNotStarted is the reason of a stop that does nothing: another run owns the host, or the chain started none.
const reasonNotStarted = "this run did not start the host, so it does not stop it"

// stopHost is the recorded stop of the host. A canceled run records nothing, so a resume stops the host again.
func (s *script) stopHost(ctx context.Context, cluster string) (stepResult, error) {
	err := s.e.deps.Hosts.Teardown(ctx, s.in.Project, cluster)

	switch {
	case err != nil && ctx.Err() != nil:
		return stepResult{}, err
	case err != nil:
		return stepResult{Outputs: teardownOutputs(false, err.Error())}, nil
	}

	return stepResult{Outputs: teardownOutputs(true, "")}, nil
}
