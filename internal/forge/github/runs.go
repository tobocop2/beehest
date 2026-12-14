package github

import (
	"context"
	"strconv"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// The most rows that a read of runs or workflows asks for. An answer that fills the limit may be cut off and is refused.
const (
	runListLimit      = 200
	workflowListLimit = 100
	runFields         = "databaseId,headSha,status,conclusion,workflowName"
	stateActive       = "active"
	cmdRunList        = "gh run list"
	cmdWorkflowList   = "gh workflow list"
	argRun            = "run"
)

// WorkflowRuns lists the workflow runs of a branch, newest first. It runs `gh run list --branch <branch> --json ...`, see https://cli.github.com/manual/gh_run_list
// A list that fills the limit may be cut off and is refused.
func (f *Forge) WorkflowRuns(ctx context.Context, branch string) ([]model.WorkflowRun, error) {
	base := "cannot list the workflow runs of branch " + branch

	done := f.run.Run(ctx, []string{argRun, argList, argRepo, f.repo, "--branch", branch, argLimit, strconv.Itoa(runListLimit), argJSON, runFields})
	if done.ExitCode != 0 {
		return nil, refused(done, "%s", base)
	}

	runs, err := model.Decode[[]model.WorkflowRun](cmdRunList, done.Stdout)
	if err != nil {
		return nil, forge.Refusal(base, err)
	}

	if len(runs) >= runListLimit {
		return nil, forge.Refuse("%s: the list returned %d of a limit of %d, so it may be cut off", base, len(runs), runListLimit)
	}

	return runs, nil
}

// CancelRun asks GitHub to cancel one run. It runs `gh run cancel <id>`, see https://cli.github.com/manual/gh_run_cancel
func (f *Forge) CancelRun(ctx context.Context, id int64) error {
	done := f.run.Run(ctx, []string{argRun, "cancel", strconv.FormatInt(id, 10), argRepo, f.repo})
	if done.ExitCode != 0 {
		return refused(done, "cannot cancel workflow run %d", id)
	}

	return nil
}

// RerunRun starts one run again, with every job. It runs `gh run rerun <id>`, see https://cli.github.com/manual/gh_run_rerun
func (f *Forge) RerunRun(ctx context.Context, id int64) error {
	done := f.run.Run(ctx, []string{argRun, "rerun", strconv.FormatInt(id, 10), argRepo, f.repo})
	if done.ExitCode != 0 {
		return refused(done, "cannot rerun workflow run %d", id)
	}

	return nil
}

// workflowRow is the part of a workflow that the count reads.
type workflowRow struct {
	State string `json:"state"`
}

// ActiveWorkflows counts the workflows of the repository whose state is active. It runs `gh workflow list --json state`, see https://cli.github.com/manual/gh_workflow_list
// A list that fills the limit may be cut off and is refused.
func (f *Forge) ActiveWorkflows(ctx context.Context) (int, error) {
	base := "cannot list the workflows of " + f.repo

	done := f.run.Run(ctx, []string{"workflow", argList, argRepo, f.repo, argLimit, strconv.Itoa(workflowListLimit), argJSON, "state"})
	if done.ExitCode != 0 {
		return 0, refused(done, "%s", base)
	}

	rows, err := model.Decode[[]workflowRow](cmdWorkflowList, done.Stdout)
	if err != nil {
		return 0, forge.Refusal(base, err)
	}

	if len(rows) >= workflowListLimit {
		return 0, forge.Refuse("%s: the list returned %d of a limit of %d, so it may be cut off", base, len(rows), workflowListLimit)
	}

	return countActive(rows), nil
}

// countActive counts the workflows whose state is active.
func countActive(rows []workflowRow) int {
	active := 0

	for _, row := range rows {
		if row.State == stateActive {
			active++
		}
	}

	return active
}
