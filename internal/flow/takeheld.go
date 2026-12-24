package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/takeover"
)

// takeRecord is the oldest take of one pull request that an open run recorded with the code 0.
type takeRecord struct {
	run, item string
	at        time.Time
}

// recordedTake is the part of a pr_take record that the check of the open runs reads. A record of an older build has no pr and reads as 0.
type recordedTake struct {
	Code int `json:"code"`
	PR   int `json:"pr"`
}

// holds reports whether the record is a take with the code 0 of the pull request pr.
func (r recordedTake) holds(pr int) bool { return r.Code == 0 && r.PR == pr }

// takeHeld refuses a take of a pull request that another open run of the project holds, and refuses when the open runs cannot be read.
func (w runWrites) takeHeld(ctx context.Context, project string, req TakeRequest) (takeover.Result, bool) {
	nothing := "Nothing posted."
	if req.Request.Mode == takeover.ModeTake {
		nothing = "Nothing assigned."
	}

	records, err := openTakes(ctx, w.e.store(), project, req.Request.PR)
	if err != nil {
		return takeover.Result{Code: takeover.CodeGuard, Lines: []string{fmt.Sprintf("REFUSE: cannot read the open runs: %v. %s", err, nothing)}}, true
	}

	holder, held := holderOf(w.run, records)
	if !held {
		return takeover.Result{}, false
	}

	return takeover.Result{Code: takeover.CodeGuard, Lines: []string{fmt.Sprintf("REFUSE: #%d is held by the run of item %s, which is still open. %s", req.Request.PR, holder.item, nothing)}}, true
}

// holderOf returns the run with the oldest record, the run id breaking a tie, and false when no run has a record or self is that run.
func holderOf(self string, records []takeRecord) (takeRecord, bool) {
	if len(records) == 0 {
		return takeRecord{}, false
	}

	oldest := slices.MinFunc(records, func(a, b takeRecord) int {
		if byTime := a.at.Compare(b.at); byTime != 0 {
			return byTime
		}

		return strings.Compare(a.run, b.run)
	})

	return oldest, oldest.run != self
}

// openTakes lists, for each open run of the project, its oldest take of the pull request with the code 0. A run with none is left out.
func openTakes(ctx context.Context, view storeView, project string, pr int) ([]takeRecord, error) {
	open, err := view.Open(ctx, "", dbos.WithFilterName(itemName), dbos.WithFilterLoadInput(true))
	if err != nil {
		return nil, fmt.Errorf("list the open runs: %w", err)
	}

	return takesOfRuns(view, open, project, pr)
}

// takesOfRuns is openTakes for the runs in rows.
func takesOfRuns(view storeView, rows []dbos.WorkflowStatus, project string, pr int) ([]takeRecord, error) {
	var records []takeRecord

	for _, row := range rows {
		record, found, err := takeOfRun(view, row, project, pr)
		if err != nil {
			return nil, err
		}

		if found {
			records = append(records, record)
		}
	}

	return records, nil
}

// takeOfRun reads the oldest take of the pull request of one run. A run of another project has none.
func takeOfRun(view storeView, row dbos.WorkflowStatus, project string, pr int) (takeRecord, bool, error) {
	in, err := (run{Status: row}).input()
	if err != nil || in.Project != project {
		return takeRecord{}, false, err
	}

	record, found, err := oldestTake(view, row.ID, pr)
	record.item = in.Item

	return record, found, err
}

// oldestTake reads the steps of a run and returns its oldest pr_take record with the code 0 for the pull request.
func oldestTake(view storeView, id string, pr int) (takeRecord, bool, error) {
	steps, err := dbos.GetWorkflowSteps(view.flow, id, dbos.WithStepsLoadOutput(true))
	if err != nil {
		return takeRecord{}, false, fmt.Errorf("read the steps of %s: %w", id, err)
	}

	oldest, found := takeRecord{run: id}, false

	for _, step := range steps {
		if taken, ok := takeOfStep(step); ok && taken.holds(pr) && (!found || step.CompletedAt.Before(oldest.at)) {
			oldest.at, found = step.CompletedAt, true
		}
	}

	return oldest, found, nil
}

// takeOfStep decodes a finished pr_take step. A step of another name, a failed step and an unreadable record give false.
func takeOfStep(step dbos.StepInfo) (recordedTake, bool) {
	var record struct {
		Outputs recordedTake `json:"outputs"`
	}

	text, isText := step.Output.(string)
	if !isTakeName(step.StepName) || !isText || step.Error != nil || json.Unmarshal([]byte(text), &record) != nil {
		return recordedTake{}, false
	}

	return record.Outputs, true
}

// isTakeName reports whether name is `pr_take#<n>` or `pr_take:<label>#<n>`. A sub-step of a take has no number after its last hash.
func isTakeName(name string) bool {
	split := strings.LastIndex(name, "#")
	if split < 0 {
		return false
	}

	_, err := strconv.Atoi(name[split+1:])
	head := name[:split]

	return err == nil && (head == prTakeKind || strings.HasPrefix(head, prTakeKind+":"))
}
