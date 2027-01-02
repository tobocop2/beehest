package program

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// HostJobRunner runs a command of a host as two calls: Submit starts the job, and Await waits for its end.
type HostJobRunner interface {
	Submit(ctx context.Context, request Request) (model.JobID, error)
	Await(ctx context.Context, request Request, id model.JobID) (Output, error)
}

// onHost runs the command on the host in one call: it submits the job and waits for it. A context that ends with the cause host.ErrCanceled stops the job, and any other end leaves it. The engine calls Submit and Await as two recorded steps instead.
func (p Programs) onHost(ctx context.Context, request Request) (Output, error) {
	h, err := p.Hosts(request.Project, request.BuildHost)
	if err != nil {
		return Output{}, err
	}

	id, err := p.submitOn(ctx, h, request)
	if err != nil {
		return Output{}, err
	}

	out, err := awaitOn(ctx, h, request, id)
	if err != nil && errors.Is(context.Cause(ctx), host.ErrCanceled) {
		err = errors.Join(err, stopOn(ctx, h, request, id))
	}

	return out, err
}

// stopOn stops the job under a context that the end of ctx does not reach. The error names a job that cannot be stopped.
func stopOn(ctx context.Context, h host.Host, request Request, id model.JobID) error {
	if err := h.Cancel(context.WithoutCancel(ctx), id); err != nil {
		return fmt.Errorf("stop job %s of item %s on the host: %w", id, request.Item, err)
	}

	return nil
}

// HostJobs gives the engine the two calls of a host job. A build with no hosts has none, so the engine runs a call with a host in one call of Run.
func (p Programs) HostJobs() HostJobRunner { //nolint:ireturn // the engine takes the runner as an interface, and a build with no hosts has none
	if p.Hosts == nil {
		return nil
	}

	return p
}

// Submit starts the command of a request on its host and returns the id of the job. The key of the job is the key of the step that calls it.
func (p Programs) Submit(ctx context.Context, request Request) (model.JobID, error) {
	h, err := p.Hosts(request.Project, request.BuildHost)
	if err != nil {
		return "", err
	}

	return p.submitOn(ctx, h, request)
}

// Await waits for the job that Submit started and returns its end as the output of the command.
func (p Programs) Await(ctx context.Context, request Request, id model.JobID) (Output, error) {
	h, err := p.Hosts(request.Project, request.BuildHost)
	if err != nil {
		return Output{}, err
	}

	return keptOutput(ctx, request, func(ctx context.Context) (Output, error) { return awaitOn(ctx, h, request, id) })
}

// submitOn starts the command as a job on h. A request with At runs in a clone at that commit, which the job makes itself. Any other request gets no code and pays for no clone.
func (p Programs) submitOn(ctx context.Context, h host.Host, request Request) (model.JobID, error) {
	spec := model.JobSpec{Name: "beehest-" + request.Item, Command: shellLine(request.Run), Key: host.JobKey(ctx), Slot: model.Slot{Class: request.SlotClass, Count: request.SlotCount, Whole: request.WholeHost}}

	if request.At != "" {
		if p.Clone == nil {
			return "", fmt.Errorf("%w: item %s, commit %s", errNoCheckout, request.Item, request.At)
		}

		var err error
		if spec.Folder, spec.Command, err = p.Clone(ctx, h, request.Project, request.BuildHost, request.At, spec.Command); err != nil {
			return "", fmt.Errorf("give the command of item %s the code of commit %s: %w", request.Item, request.At, err)
		}
	}

	id, err := h.Submit(ctx, spec)
	if err != nil {
		return "", fmt.Errorf("submit the command of item %s to the host: %w", request.Item, err)
	}

	return id, nil
}

// awaitOn waits for the job with the place of the request in the context, which the disk guard of the host reads when the wait begins.
// A beehest that starts again waits for the same jobs with the place that the engine restores, so the place does not depend on the submit.
// The host can end a job red and then fail to bank its work or to release it. A gate keeps that red result (see keptRed).
func awaitOn(ctx context.Context, h host.Host, request Request, id model.JobID) (Output, error) {
	state, err := host.WaitJob(host.WithPlace(ctx, request.Place), h, id)

	waited, err := model.SplitWaited(err)
	if err != nil {
		err = fmt.Errorf("wait for the command of item %s on the host: %w", request.Item, err)
		if request.Gate && state == model.JobFailed {
			out, logErr := withLog(ctx, h, id, state)

			return keptRed(ctx, request, out, errors.Join(err, logErr))
		}

		return Output{}, fmt.Errorf("%s%w", endedBefore(ctx, h, id, state), err)
	}

	out, err := withLog(ctx, h, id, state)
	if waited != "" && err != nil {
		err = fmt.Errorf("%w. In this run %s", err, waited)
	}

	return out, err
}

// shownLogLines is the most lines of the log of a job that an error shows.
const shownLogLines = 20

// endedBefore says how a job ended whose end the host then refused, such as for work that is not banked: its state and the last lines of its log.
// It comes before the refusal, which would else hide the error of the job itself. It is empty for a job that has no final state.
func endedBefore(ctx context.Context, h host.Host, id model.JobID, state model.JobState) string {
	if !state.Terminal() {
		return ""
	}

	log, err := h.Log(ctx, id)
	if err != nil {
		return fmt.Sprintf("the command ended as %s, and its log could not be read: %v\n", state, err)
	}

	lines := strings.Split(strings.TrimSpace(log), "\n")

	return fmt.Sprintf("the command ended as %s. The end of its log:\n%s\n", state, strings.Join(lines[max(0, len(lines)-shownLogLines):], "\n"))
}

// withLog maps the end state of a host job as hostOutput does. A job that succeeded or failed also gives the end of its log as stdout, so a workflow reads what the program printed.
// A log that cannot be read leaves stdout empty and says so on stderr: the exit code still says how the job ended.
func withLog(ctx context.Context, h host.Host, id model.JobID, state model.JobState) (Output, error) {
	out, err := hostOutput(state)
	if err != nil {
		return out, err
	}

	log, logErr := h.Log(ctx, id)
	if logErr != nil {
		out.Stderr = "beehest: the log of the host job could not be read: " + logErr.Error()

		return out, nil
	}

	out.Stdout = log
	model.SetPrinted(ctx, log)

	return out, nil
}

// hostOutput maps the end state of a host job to an exit code. Any state other than succeeded or failed is an error.
func hostOutput(state model.JobState) (Output, error) {
	if state == model.JobSucceeded {
		return Output{}, nil
	}

	if state == model.JobFailed {
		return Output{RC: 1}, nil
	}

	return Output{}, fmt.Errorf("%w: %s", ErrHostJob, hostAdvice(state))
}

// hostAdvice says what a person can do about a host job that ended in a state other than succeeded or failed.
func hostAdvice(state model.JobState) string {
	switch state {
	case model.JobDied:
		return "the job died: the scheduler holds no record of it. Run the command again"
	case model.JobStale:
		return "the job was stopped because its log did not grow for `host.stale_minutes`. Read the log on the host, raise `host.stale_minutes` if the command is slow, then run it again"
	case model.JobDiskFull:
		return "the job has no result because the host ran under its free-space floor `host.disk_floor_gb`. Free disk space on the host, then run it again"
	case model.JobTimedOut:
		return "the job was stopped by the run limit `host.max_run`. Raise `host.max_run` if the command is slow, then run it again"
	case model.JobPending, model.JobRunning, model.JobCanceled, model.JobUnknown, model.JobLost, model.JobSucceeded, model.JobFailed:
	}

	return "the state is " + string(state)
}

// shellLine quotes each word and joins them with spaces.
func shellLine(words []string) string {
	quoted := make([]string, len(words))
	for i, word := range words {
		quoted[i] = model.ShellQuote(word)
	}

	return strings.Join(quoted, " ")
}
