package github

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// The most rows that a read of workflows asks for. An answer that fills the limit may be cut off and is refused.
const (
	workflowListLimit = 100
	stateActive       = "active"
	cmdWorkflowList   = "gh workflow list"
	argRun            = "run"
	runsPageSize      = "100"
)

// liveStatuses are the statuses of a run that has not ended, in the order that a run takes them, so that a run that moves on between two reads is met by a later one.
func liveStatuses() []string {
	return []string{"requested", "waiting", "pending", "queued", "in_progress"}
}

// branchEvents are the events of the runs that the push or the pull request of a branch starts.
func branchEvents() []string {
	return []string{"push", "pull_request"}
}

// runPage is one page of the REST list of workflow runs, see https://docs.github.com/en/rest/actions/workflow-runs
type runPage struct {
	Runs []runRow `json:"workflow_runs"`
}

// runRow is the part of a workflow run that the engine reads.
type runRow struct {
	ID             int64  `json:"id"`
	Path           string `json:"path"`
	HeadSHA        string `json:"head_sha"`
	Status         string `json:"status"`
	Conclusion     string `json:"conclusion"`
	Event          string `json:"event"`
	HeadRepository struct {
		FullName string `json:"full_name"`
	} `json:"head_repository"`
}

// WorkflowRuns lists the runs of a branch that a push or a pull request of this repository started: each run that has not ended, and with a tip also each run at that commit.
// The forge filters a run list by the name of the branch only, so a run of a fork or of another event is left out here.
// A run that ended at another commit is never read, so the history of the branch does not count.
func (f *Forge) WorkflowRuns(ctx context.Context, branch, tip string) ([]model.WorkflowRun, error) {
	out := []model.WorkflowRun{}
	seen := map[int64]bool{}

	for _, filter := range runFilters(tip) {
		rows, err := f.runRows(ctx, "actions/runs?branch="+url.QueryEscape(branch)+"&per_page="+runsPageSize+"&"+filter, branch)
		if err != nil {
			return nil, err
		}

		for _, row := range rows {
			if !seen[row.ID] && f.ofTheBranch(row) {
				seen[row.ID] = true
				out = append(out, model.WorkflowRun{ID: row.ID, Workflow: row.Path, HeadSHA: row.HeadSHA, Status: row.Status, Conclusion: row.Conclusion})
			}
		}
	}

	return out, nil
}

// runFilters are the filters of the reads: one for each status of a run that has not ended, and with a tip one for the runs at that commit.
func runFilters(tip string) []string {
	filters := make([]string, 0, len(liveStatuses())+1)
	for _, status := range liveStatuses() {
		filters = append(filters, "status="+status)
	}

	if tip != "" {
		filters = append(filters, "head_sha="+url.QueryEscape(tip))
	}

	return filters
}

// runRows reads every page of a run list and joins the runs.
func (f *Forge) runRows(ctx context.Context, path, branch string) ([]runRow, error) {
	base := "cannot list the workflow runs of branch " + branch

	done := f.run.Run(ctx, []string{argAPI, argPaginate, argSlurp, "repos/" + f.repo + "/" + path})
	if done.ExitCode != 0 {
		return nil, refused(done, "%s", base)
	}

	pages, err := model.Decode[[]runPage](cmdAPI+" "+path, done.Stdout)
	if err != nil {
		return nil, forge.Refusal(base, err)
	}

	var rows []runRow
	for _, page := range pages {
		rows = append(rows, page.Runs...)
	}

	return rows, nil
}

// ofTheBranch says whether the branch of this repository started the run: its head is here, and a push or a pull request started it.
func (f *Forge) ofTheBranch(row runRow) bool {
	return strings.EqualFold(row.HeadRepository.FullName, f.repo) && slices.Contains(branchEvents(), row.Event)
}

// BranchTip returns the commit at the tip of a branch of the repository. It reads `repos/<repo>/git/ref/heads/<branch>`, see https://docs.github.com/en/rest/git/refs
func (f *Forge) BranchTip(ctx context.Context, branch string) (string, error) {
	parts := strings.Split(branch, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}

	failure := "cannot read the tip of branch " + branch

	tip, err := f.text(ctx, []string{argAPI, "repos/" + f.repo + "/git/ref/heads/" + strings.Join(parts, "/"), argJQ, ".object.sha"}, failure)
	if err == nil && tip == "" {
		err = forge.Refuse("%s: the forge gave no commit", failure)
	}

	return tip, err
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

	rows, err := model.DecodeList[workflowRow](cmdWorkflowList, done.Stdout)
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
