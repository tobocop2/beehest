package flow

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// notifyStep is the recorded step that runs the notify command of the project once for each wait. A replay reads the record and runs nothing.
	notifyStep = "wait:notify"
)

// announce runs the notify command of the project when a wait opens: the configured list, then the item id and the question, each as one argument.
// The step is recorded at every wait, with or without a notify command, so the steps of a run do not depend on the config of the process that resumes it.
// A notify that fails, cannot start or hangs is logged and never fails the wait. The step error is a cancel or a refused record, and the receive that follows reports it.
func (e *Engine) announce(ctx dbos.Context, project, item, question string) {
	_, _ = runStep(e, ctx, notifyStep, func(c context.Context) (struct{}, error) { //nolint:errcheck // the receive of the wait reports a cancel or a refused record
		e.tell(c, project, item, question)

		return struct{}{}, nil
	})
}

// tell runs the notify command of the project once, with no step. It serves a notice that a cancel cannot stop, so it takes a context that the cancel does not reach.
func (e *Engine) tell(ctx context.Context, project, item, text string) {
	e.runNotify(ctx, project, item, text, "the wait still opens")
}

// runNotify runs the notify command of the project once and logs a command that did not run or exited non-zero. stays says in the log what the failure does not change.
func (e *Engine) runNotify(ctx context.Context, project, item, text, stays string) {
	facts := e.facts(project)
	if len(facts.Notify) == 0 {
		return
	}

	// The command runs in a new empty folder, never in the worktree of the item, so its folder does not depend on the worktree lookup.
	// Only the end of its output is kept, because the log takes one line of it.
	request := CommandRequest{Project: project, Item: item, Run: append(slices.Clone(facts.Notify), item, e.redact(text)), Timeout: notifyLimit(facts), EmptyFolder: true, KeepEnd: model.ReportLimit}
	out, err := e.deps.Commands.Run(ctx, request)

	switch {
	case err != nil:
		e.logger.WarnContext(ctx, "the notify command did not run; "+stays, "item", item, "error", err)
	case out.RC != 0:
		e.logger.WarnContext(ctx, "the notify command failed; "+stays, "item", item, "exit", out.RC, "stderr", lastLine(out.Stderr))
	}
}

// notifyLimit is the time that the notify command of a project can run.
func notifyLimit(facts model.Project) time.Duration {
	return cmp.Or(facts.NotifyTimeout, config.DefaultNotifyTimeout)
}

// lastLine is the last non-empty line of text.
func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")

	return strings.TrimSpace(lines[len(lines)-1])
}
