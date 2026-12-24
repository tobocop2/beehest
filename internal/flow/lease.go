package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tobocop2/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// leaseHoldName is the child workflow that holds one lease for the run that took it.
	leaseHoldName = "lease_hold"
	// leaseQueueName is the queue of the holders: one holder for each lease of a project, because the partition key is the project and the lease name.
	leaseQueueName = "lease"

	leaseTakeKind    = "lease_take"
	leaseReleaseKind = "lease_release"
	// leaseKeyword is the keyword of lease_take and lease_release that names the lease.
	leaseKeyword = "lease"
	// leaseDeadlineMark records the end of the wait of a take. It comes after the start of the holder, so a take that a resume repeats gets a new deadline.
	leaseDeadlineMark = "/deadline"
	// leaseWaitMark records whether the holder started before the deadline.
	leaseWaitMark = "/wait"
	// leaseFreeMark records the holder that a release frees. The holder reads it in the steps of the run that took the lease.
	leaseFreeMark = "/free"
	// leaseHoldStep is the one step of a holder.
	leaseHoldStep = "lease:hold"

	// defaultLeaseTimeout is how long a take waits when the call names no timeout.
	defaultLeaseTimeout = 30 * time.Minute
	// leasePoll is how often a holder and a waiting take read the store when the clock sets no poll.
	leasePoll = time.Second
)

// errLeaseOwnerGone is the end of a holder whose run is not in the store.
var errLeaseOwnerGone = errors.New("the run that took the lease is not in the store")

// LeaseInput is the input of the holder of one lease: the run that took it, the project that scopes the name and the name.
type LeaseInput struct {
	Run     string `json:"run"`
	Project string `json:"project"`
	Lease   string `json:"lease"`
}

// LeaseOutput is what a holder returns when the run freed its lease.
type LeaseOutput struct {
	Released bool `json:"released"`
}

// leaseKey is the partition key of a lease on the lease queue. A project has its own lease names.
func leaseKey(project, lease string) string { return project + "/" + lease }

// leaseHolderID is the id of the holder of the n-th take of a run. A replay of the take finds the same row.
func leaseHolderID(run, lease string, n int) string {
	return fmt.Sprintf("%s/lease/%s/%d", run, lease, n)
}

// registerLeaseQueue adds the queue of the holders: one holder for each lease of a project, no limit across leases.
func (e *Engine) registerLeaseQueue() error {
	options := []dbos.QueueOption{dbos.WithPartitionConcurrency(partitionLimit)}
	if poll := e.deps.Clock.Poll; poll > 0 {
		options = append(options, dbos.WithQueueBasePollingInterval(poll))
	}

	queue, err := dbos.RegisterQueue(e.ctx, leaseQueueName, options...)
	if err != nil {
		return fmt.Errorf("register the lease queue: %w", err)
	}

	e.leaseQueue = queue

	return nil
}

// leaseHold is the holder of a lease. The queue starts it when no other holder of the same lease runs, and its start is the hold.
// It ends when the run that took the lease freed it, or when that run ended without freeing it.
func (e *Engine) leaseHold(ctx dbos.Context, in LeaseInput) (LeaseOutput, error) {
	holder := workflowID(ctx)

	out, err := runStep(e, ctx, leaseHoldStep, func(c context.Context) (LeaseOutput, error) { return e.holdLease(c, in, holder) })
	if stop := engineStop(e.ctx, err); stop != nil {
		return LeaseOutput{}, stop
	}

	return out, err
}

// holdLease reads the run of the lease at each poll until it freed the lease or ended. A run that reads as ended in two polls in a row ends the hold:
// a resume puts a failed run back in the queue after it reopened its holder, and the first read can come between the two.
func (e *Engine) holdLease(ctx context.Context, in LeaseInput, holder string) (LeaseOutput, error) {
	poll := time.NewTicker(cmp.Or(e.deps.Clock.Poll, leasePoll))
	defer poll.Stop()

	view := e.store()

	for endedBefore := false; ; {
		out, done, ended, err := view.pollLease(in, holder, endedBefore)
		if done {
			return out, err
		}

		endedBefore = ended

		select {
		case <-ctx.Done():
			return LeaseOutput{}, stopError(ctx)
		case <-poll.C:
		}
	}
}

// pollLease is one read of the run of the lease. done is true when the hold ends: the run freed the lease, a read failed, or the run read as ended twice.
func (v storeView) pollLease(in LeaseInput, holder string, endedBefore bool) (out LeaseOutput, done, ended bool, err error) {
	freed, ended, err := v.leaseState(in, holder)

	switch {
	case err != nil:
		return LeaseOutput{}, true, false, err
	case freed:
		return LeaseOutput{Released: true}, true, ended, nil
	case ended && endedBefore:
		return LeaseOutput{}, true, ended, fmt.Errorf("the run %s ended inside the lease section of %q. Free a lease with lease_release before the run ends", in.Run, in.Lease)
	}

	return LeaseOutput{}, false, ended, nil
}

// leaseState reads the run that took the lease: whether it freed the lease of holder, and whether it ended. A run that moves to another build reads as open.
func (v storeView) leaseState(in LeaseInput, holder string) (freed, ended bool, err error) {
	rows, err := v.List(dbos.WithFilterWorkflowIDs(in.Run))
	if err != nil {
		return false, false, fmt.Errorf("read the run %s of the lease %q: %w", in.Run, in.Lease, err)
	}

	if len(rows) == 0 {
		return false, false, fmt.Errorf("%w: %s", errLeaseOwnerGone, in.Run)
	}

	freed, err = v.leaseFreed(in.Run, holder)
	if err != nil {
		return false, false, err
	}

	return freed, run{Status: rows[0]}.terminal(), nil
}

// isFreeMark reports whether the record is the mark of a lease_release call.
func isFreeMark(record dbos.StepInfo) bool {
	return strings.HasPrefix(record.StepName, leaseReleaseKind) && strings.HasSuffix(record.StepName, leaseFreeMark)
}

// leaseFreed reports whether the run recorded the release of the lease that holder holds. The read of the outputs comes only after a mark exists, so a run with no release costs one read of the step names.
func (v storeView) leaseFreed(id, holder string) (bool, error) {
	names, err := dbos.GetWorkflowSteps(v.flow, id, dbos.WithStepsLoadOutput(false))
	if err != nil {
		return false, fmt.Errorf("read the steps of %s: %w", id, err)
	}

	if !slices.ContainsFunc(names, isFreeMark) {
		return false, nil
	}

	records, err := dbos.GetWorkflowSteps(v.flow, id, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return false, fmt.Errorf("read the steps of %s: %w", id, err)
	}

	return slices.ContainsFunc(records, func(record dbos.StepInfo) bool {
		return isFreeMark(record) && strings.Trim(fmt.Sprint(record.Output), `"`) == holder
	}), nil
}

// leaseCall is the arguments of a lease_take or lease_release call.
type leaseCall struct {
	lease   string
	label   string
	timeout time.Duration
}

// leaseTakeArgs reads the arguments of a lease_take call with the rules of the check.
func leaseTakeArgs(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (leaseCall, error) {
	call := leaseCall{timeout: defaultLeaseTimeout}

	var timeout string

	err := unpack(b, args, kwargs, map[string]any{leaseKeyword: &call.lease, timeoutKeyword: &timeout, nameKeyword: &call.label})
	if err == nil {
		err = workflow.CheckLeaseName(call.lease)
	}

	if err != nil || timeout == "" {
		return call, err
	}

	call.timeout, err = workflow.Deadline(timeoutKeyword, timeout)

	return call, err
}

// leaseReleaseArgs reads the arguments of a lease_release call.
func leaseReleaseArgs(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (leaseCall, error) {
	var call leaseCall

	if err := unpack(b, args, kwargs, map[string]any{leaseKeyword: &call.lease, nameKeyword: &call.label}); err != nil {
		return leaseCall{}, err
	}

	return call, workflow.CheckLeaseName(call.lease)
}

// leaseTakeOutputs are the result fields of a lease_take: whether the run holds the lease.
func leaseTakeOutputs(acquired bool) map[string]any {
	return map[string]any{"acquired": acquired}
}

// leaseReleaseOutputs are the result fields of a lease_release: the lease is free.
func leaseReleaseOutputs() map[string]any {
	return map[string]any{"released": true}
}

// leaseTake takes the named lease of the project. A call that waits the whole timeout for a run that holds the lease returns acquired false and fails nothing.
// The call queues a holder on the lease queue and waits until the queue starts it. A run that holds the lease takes it a second time only after lease_release.
// A build with Waits is a dry run: it takes the lease at once and queues nothing.
func (s *script) leaseTake(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := leaseTakeArgs(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	if _, held := s.leases[call.lease]; held {
		return nil, fmt.Errorf("lease_take of %q: this run already holds the lease. Call lease_release before the run takes it again", call.lease)
	}

	outputs, err := s.takeLease(call)
	if err != nil {
		return nil, err
	}

	return result(outputs)
}

// takeLease waits for the lease, records the result of the call and notes the lease when the run holds it.
func (s *script) takeLease(call leaseCall) (map[string]any, error) {
	acquired, holder, err := s.acquireLease(call)
	if err != nil {
		return nil, err
	}

	outputs, err := s.durableOutputs(leaseTakeKind, call.label, nil, func(context.Context, string) (stepResult, error) {
		return stepResult{Outputs: leaseTakeOutputs(acquired)}, nil
	})
	if err != nil {
		return nil, err
	}

	s.keepLease(call.lease, holder, outputs)

	return outputs, nil
}

// keepLease notes that this execution of the run holds the lease, when the recorded result says so. The script of a replay makes the same calls, so the note is the same.
func (s *script) keepLease(lease, holder string, outputs map[string]any) {
	if held, ok := outputs["acquired"].(bool); ok && held {
		if s.leases == nil {
			s.leases = map[string]string{}
		}

		s.leases[lease] = holder
	}
}

// acquireLease queues the holder of the lease and waits for its start. The holder is a child of this run with a fixed id, so a replay finds the row that the first run queued.
// The deadline is recorded after the queue call, so a resume that repeats the take waits for the full timeout again.
func (s *script) acquireLease(call leaseCall) (acquired bool, holder string, err error) {
	if s.e.deps.Waits != nil {
		return true, "", nil
	}

	base := s.nextName(leaseTakeKind, call.label)

	holder, err = s.queueHolder(call)
	if err != nil {
		return false, "", err
	}

	acquired, err = s.waitForHolder(base, holder, call.timeout)

	return acquired, holder, err
}

// waitForHolder records the deadline of the take, then waits for the start of the holder until that deadline. A replay reads both from the record.
func (s *script) waitForHolder(base, holder string, timeout time.Duration) (bool, error) {
	millis, err := runStep(s.e, s.ctx, base+leaseDeadlineMark, func(context.Context) (int64, error) {
		return s.e.deps.Clock.reading().Add(timeout).UnixMilli(), nil
	})
	if err != nil {
		return false, err
	}

	return runStep(s.e, s.ctx, base+leaseWaitMark, func(c context.Context) (bool, error) {
		return s.e.awaitLease(c, holder, time.UnixMilli(millis))
	})
}

// queueHolder queues the holder of the take on the lease queue, in the partition of its project and lease, and returns its id.
func (s *script) queueHolder(call leaseCall) (string, error) {
	holder := leaseHolderID(workflowID(s.ctx), call.lease, s.counts[leaseTakeKind]+1)
	in := LeaseInput{Run: workflowID(s.ctx), Project: s.in.Project, Lease: call.lease}

	if _, err := dbos.RunWorkflow(s.ctx, s.e.leaseHold, in, dbos.WithQueue(s.e.leaseQueue), dbos.WithQueuePartitionKey(leaseKey(in.Project, in.Lease)), dbos.WithWorkflowID(holder)); err != nil {
		return "", fmt.Errorf("queue the lease %q of item %s: %w", call.lease, s.in.Item, err)
	}

	return holder, nil
}

// awaitLease waits until the queue starts the holder, which is the moment the run holds the lease. At the deadline it cancels the holder that still waits, so the lease
// stays free for the runs behind it. A holder that is no longer queued or running is not a hold.
func (e *Engine) awaitLease(ctx context.Context, holder string, deadline time.Time) (bool, error) {
	poll := time.NewTicker(cmp.Or(e.deps.Clock.Poll, leasePoll))
	defer poll.Stop()

	view := e.store()

	for {
		done, acquired, err := e.holderGate(view, holder, deadline)
		if done {
			return acquired, err
		}

		select {
		case <-ctx.Done():
			return false, stopError(ctx)
		case <-poll.C:
		}
	}
}

// holderGate reads the holder once. done is true when the wait ends: the holder started (acquired), it is no longer queued, the deadline passed or a read failed.
func (e *Engine) holderGate(view storeView, holder string, deadline time.Time) (done, acquired bool, err error) {
	rows, err := view.Exact(dbos.WithFilterWorkflowIDs(holder))
	if err != nil {
		return true, false, fmt.Errorf("read the holder %s of the lease: %w", holder, err)
	}

	if len(rows) == 0 {
		return true, false, fmt.Errorf("%w: %s", errNoRow, holder)
	}

	switch status := rows[0].Status; {
	case status == dbos.WorkflowStatusPending:
		return true, true, nil
	case status != dbos.WorkflowStatusEnqueued && status != dbos.WorkflowStatusDelayed:
		return true, false, nil
	case !e.deps.Clock.reading().Before(deadline):
		return true, false, e.dropHolder(holder)
	}

	return false, false, nil
}

// dropHolder cancels the holder of a take that timed out, so the queue never starts it.
func (e *Engine) dropHolder(holder string) error {
	if err := dbos.CancelWorkflows(dbos.WithoutCancel(e.ctx), []string{holder}); err != nil {
		return fmt.Errorf("cancel the holder %s of the lease that timed out: %w", holder, err)
	}

	return nil
}

// leaseRelease frees a lease that this run holds. The mark that names the holder is a recorded step, so the holder reads the release from the steps of the run
// and a crash cannot lose it. A lease that the run does not hold is refused: one never taken, one with acquired false and one already freed.
func (s *script) leaseRelease(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := leaseReleaseArgs(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	holder, held := s.leases[call.lease]
	if !held {
		return nil, fmt.Errorf("lease_release of %q: this run does not hold the lease. Take it with lease_take first, and free it once", call.lease)
	}

	outputs, err := s.freeLease(call, holder)
	if err != nil {
		return nil, err
	}

	return result(outputs)
}

// freeLease records the mark that names the holder, which a dry run does not write, then records the result of the call and forgets the lease.
func (s *script) freeLease(call leaseCall, holder string) (map[string]any, error) {
	if s.e.deps.Waits == nil {
		mark := s.nextName(leaseReleaseKind, call.label) + leaseFreeMark

		if _, err := runStep(s.e, s.ctx, mark, func(context.Context) (string, error) { return holder, nil }); err != nil {
			return nil, fmt.Errorf("lease_release of %q: record the free mark %s: %w", call.lease, mark, err)
		}
	}

	outputs, err := s.durableOutputs(leaseReleaseKind, call.label, nil, func(context.Context, string) (stepResult, error) {
		return stepResult{Outputs: leaseReleaseOutputs()}, nil
	})
	if err != nil {
		return nil, err
	}

	delete(s.leases, call.lease)

	return outputs, nil
}

// leaseRewindTarget returns the queue and the partition that a rewound holder goes back to: the lease queue, in the partition of its project and lease.
func leaseRewindTarget(row dbos.WorkflowStatus) (queue, partition string, err error) {
	var in LeaseInput
	if err := json.Unmarshal([]byte(fmt.Sprint(row.Input)), &in); err != nil {
		return "", "", fmt.Errorf("read the input of %s: %w", row.ID, err)
	}

	return leaseQueueName, leaseKey(in.Project, in.Lease), nil
}
