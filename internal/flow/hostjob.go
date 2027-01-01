package flow

import (
	"context"
	"errors"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
)

// commandJobName is the step that records the host job of a command call before the wait for it.
const commandJobName = "command:job"

// HostJobRunner starts the host job of a command call and waits for it in two calls, so the engine records the job id between them.
// Submit is called first and returns the id. Await is called with that id, in a later step, and returns what the job printed.
// Commands.HostJobs returns it, or nil for commands that run a call with a host in one call of Run.
type HostJobRunner interface {
	Submit(ctx context.Context, request CommandRequest) (model.JobID, error)
	Await(ctx context.Context, request CommandRequest, job model.JobID) (CommandOutput, error)
}

// commandCall runs the host job of a command call as recorded steps. A call with a host is two steps: command:job submits the job and records its id, and
// command waits for that job. A crash between the two leaves the id on record, so the replay waits for the same job and starts no second one.
// A call with no host, a call whose host is this machine, or commands with no host job runner, is one step.
func (e *Engine) commandCall(ctx dbos.Context, in ExclusiveInput) (CommandOutput, error) {
	jobs := e.deps.Commands.HostJobs()
	if !splitsHostJob(jobs, in) {
		return runStep(e, ctx, kindCommand, func(c context.Context) (CommandOutput, error) { return e.claimedCommand(c, in) })
	}

	job, err := runStep(e, ctx, commandJobName, func(c context.Context) (model.JobID, error) {
		if err := e.stopLeftJobs(c, workflowOf(ctx), in); err != nil {
			return "", err
		}

		return e.claimedSubmit(c, jobs, in)
	})
	if err != nil {
		return CommandOutput{}, err
	}

	return runStep(e, ctx, kindCommand, func(c context.Context) (CommandOutput, error) { return e.awaitHostJob(c, jobs, in, job) })
}

// splitsHostJob says whether a command call runs as a submit and a wait: the commands have a host job runner and the call runs on another machine.
// It reads the host that the call recorded when it was queued, so a replay runs the same steps.
func splitsHostJob(jobs HostJobRunner, in ExclusiveInput) bool {
	return jobs != nil && in.Request.Host != "" && in.HostKey != localKey
}

// claimedSubmit submits the host job of a command call under the claim of the run that queued it. A claim that ends in the middle of the call cuts it.
// The error then reads as a refusal of the claim check, so a resume submits again, and the key of the call gives back a job that the host already started.
func (e *Engine) claimedSubmit(ctx context.Context, jobs HostJobRunner, in ExclusiveInput) (job model.JobID, err error) {
	request := in.Request
	request.SlotCount, request.WholeHost = in.SlotCount, in.WholeHost

	err = claimedCall(ctx, e.queuedClaim(in), func(c context.Context) error {
		job, err = jobs.Submit(c, request)
		if err == nil {
			return nil
		}

		_, lost := e.claimed(in.Run, in.RunItem, in.Project)

		return errors.Join(lost, err)
	})

	return job, err
}

// awaitHostJob waits for the host job of a command call and removes the secrets of the run from what it printed. It asks no claim: the job goes on when its run
// loses the claim, so the wait goes on too and the call stores the real end of the job.
func (e *Engine) awaitHostJob(ctx context.Context, jobs HostJobRunner, in ExclusiveInput, job model.JobID) (CommandOutput, error) {
	out, err := jobs.Await(ctx, in.placed(), job)
	out.Stdout, out.Stderr = e.redact(out.Stdout), e.redact(out.Stderr)

	return out, err
}
