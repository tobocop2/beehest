package gate

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// localProgram runs the gate of a project with a gate_program on this machine. It runs the job text of the host gate in a new folder: a clone of the head,
// the base files copied over the gate paths, the gate command, and the final compare. The tree of the item is only read, so the head code cannot reach it.
func (g Gate) localProgram(ctx context.Context, request Request, head string) (Result, error) {
	if err := request.needBase(); err != nil {
		return Result{}, err
	}

	root, err := os.MkdirTemp("", clonePrefix)
	if err != nil {
		return Result{}, fmt.Errorf("make the folder of the gate copy: %w", err)
	}

	defer os.RemoveAll(root)

	src := jobSource{from: request.Dir, cloneURL: request.CloneURL, tools: g.jobTools, local: true}
	command := jobCommand(request.Project, request.pins, src, head, root+"/job", "", request.anchor())
	out, printed, code := g.runJob(ctx, request.Dir, root, command)

	result, err := localVerdict(ctx, request, head, out, code)
	result.Printed = jobPrinted(result.Passed, request.Project, head, printed)

	return result, err
}

// runJob runs the command of a gate_program job with the ProgramShell of the gate, or with its Shell in root. It also gives what the command printed.
func (g Gate) runJob(ctx context.Context, from, root, command string) (out, printed string, code int) {
	ctx, kept := model.KeepPrinted(ctx)
	if g.program != nil {
		out, code = g.program(ctx, from, root, command)
	} else {
		out, code = g.shell(ctx, root, command)
	}

	return out, kept.Text(), code
}

// jobPrinted is the end of what the command of a gate_program job printed, read as the log of a failed job. A job that passed gives none.
func jobPrinted(passed bool, project model.Project, head, printed string) string {
	if passed {
		return ""
	}

	return failedJob(project, head, printed).Report
}

// localVerdict reads the result of a gate_program job from its exit code and its log, as the host gate reads the log of a failed job.
// A job that exited 0 passed the gate command, the test check and the final compare, so its log holds nothing that changes the verdict.
func localVerdict(ctx context.Context, request Request, head, out string, code int) (Result, error) {
	project := request.Project

	switch {
	case code == model.ExitDiskFull:
		return aborted(project, head, out), nil
	case code > signalBase:
		return signaled(ctx, project, head, out, code)
	case code == model.ExitTimedOut:
		return timedOut(request, head, out), nil
	case code == 0:
		steps := hostSteps(project, StatusPass)
		giveCounts(steps, out, project)

		return Result{Passed: true, Head: head, Steps: steps}, nil
	}

	return failedJob(project, head, out), nil
}

// failedJob is the result of a gate_program job that exited with a code other than 0: the first marker line of its log, else the report of its failed steps.
func failedJob(project model.Project, head, out string) Result {
	if marked, found := markedResult(out, project); found {
		marked.Head = head
		marked.Report = endOf(marked.Report + "\nthe log of the gate job:\n" + out)

		return marked
	}

	steps := stepMarkerResults(out, project)

	return Result{Report: strings.TrimPrefix(jobReport(out, project, steps), "\n"), Head: head, Steps: steps}
}
