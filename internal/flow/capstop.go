package flow

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ledger"
)

// The scopes of a cap that stops an agent step.
const (
	scopeRun  = "run"
	scopeTree = "tree"
	scopeWeek = "week"
)

// CapStop is a cap that holds an agent step back. The step waits for the owner to raise the cap, so the run stays open and no step fails.
// The view shows it on the run and on the line of the held step.
type CapStop struct {
	// Scope is the cap that stopped the step: run (agents.max_run_budget_usd), tree (agents.max_tree_budget_usd) or week (agents.max_week_budget_usd).
	Scope string `json:"scope"`
	// Cap is the dollars of the cap that the check read from the config.
	Cap float64 `json:"cap_usd"`
	// Spent is the dollars that the check found spent.
	Spent float64 `json:"spent_usd"`
	// Note says which key to raise.
	Note string `json:"note"`
}

// text is the note of the stop for the human view of the status.
func (c CapStop) text() string {
	return "stopped at the " + c.Scope + " cap $" + dollars(c.Cap) + ", spent $" + dollars(c.Spent)
}

// capCheck is what one check of the caps records: the stop, or nothing when the step may start.
type capCheck struct {
	Stop *CapStop `json:"stop,omitempty"`
}

// capLimit names a cap for the text of its stop.
type capLimit struct {
	scope string
	// subject is what the cap counts, and key the config key that sets it.
	subject, key, env string
	limit             float64
	// spenders names who spent the sum, for the note of the stop.
	spenders string
}

// capLookStepName is the step of a phase that looks at the run cap and the tree cap before the agent starts.
const capLookStepName = "agent/caps"

// lookAtCaps is the look at the caps that opens a phase, as a recorded step. A rerun of the phase rewinds to it, so every agent run looks first.
func (e *Engine) lookAtCaps(ctx dbos.Context, in PhaseInput) (capCheck, error) {
	return runStep(e, ctx, capLookStepName, func(context.Context) (capCheck, error) {
		return e.checkCaps(in.Call, in.Run)
	})
}

// holdAtCap records the stop that the look of a phase returned, as look number look of the try, and sleeps before the next phase looks again.
func (s *script) holdAtCap(name string, try, look int, stop *CapStop) error {
	_, err := runStep(s.e, s.ctx, name+"/budget"+strconv.Itoa(try)+"."+strconv.Itoa(look), func(context.Context) (capCheck, error) {
		return capCheck{Stop: stop}, nil
	})
	if err != nil {
		return err
	}

	return s.waitForCap()
}

// waitForCap is the durable sleep between two looks at a cap that stopped a step.
func (s *script) waitForCap() error {
	if _, err := dbos.Sleep(s.ctx, cmp.Or(s.e.deps.Clock.CapWait, capWaitFloor)); err != nil {
		return fmt.Errorf("wait for a cap of item %s to be raised: %w", s.in.Item, err)
	}

	return nil
}

// runCap is the cap of one item run, as the config of the engine sets it.
func (e *Engine) runCap() capLimit {
	return capLimit{scopeRun, "one item run", "agents.max_run_budget_usd", "BEEHEST_AGENTS_MAX_RUN_BUDGET_USD", e.maxRunBudget, "the item run"}
}

// treeCap is the cap of the item tree, as the config of the engine sets it.
func (e *Engine) treeCap() capLimit {
	return capLimit{scopeTree, "the item tree", "agents.max_tree_budget_usd", "BEEHEST_AGENTS_MAX_TREE_BUDGET_USD", e.maxTreeBudget, "the item tree"}
}

// weekCap is the cap of the last seven days over all items, as the config of the engine sets it.
func (e *Engine) weekCap() capLimit {
	return capLimit{scopeWeek, "the last seven days", "agents.max_week_budget_usd", "BEEHEST_AGENTS_MAX_WEEK_BUDGET_USD", e.maxWeekBudget, "all items"}
}

// checkCaps reads the caps and the sums they count for the item run run. A cap of 0 is not read. The run sum reads the records of the run and its lost executions in the ledger, so a resume keeps it.
// The tree and week sums read the ledger. An unknown cost can be in more than one sum, so the refusal names each cap that holds it.
func (e *Engine) checkCaps(name, run string) (capCheck, error) {
	var held []capLimit

	var unpriced []ledger.Unpriced

	for _, c := range e.capsSet() {
		spent, rows, err := e.settledSum(c, run)

		switch {
		case err != nil:
			return capCheck{}, err
		case spent.Unknown && !spent.Unreadable:
			held, unpriced = append(held, c.cap), append(unpriced, rows...)
		default:
			if stop, err := overCap(name, c.cap, spent); err != nil || stop != nil && len(held) == 0 {
				return capCheck{Stop: stop}, err
			}
		}
	}

	return capCheck{}, unknownCost(name, held, e.firstUnreported(unpriced))
}

// sumOf reads the sum that a cap counts for a run, and the executions of it that hold no cost in the ledger.
type sumOf func(id string) (agent.Spend, []ledger.Unpriced, error)

// cappedSum is a cap with the sum it counts.
type cappedSum struct {
	cap capLimit
	sum sumOf
}

// capsSet lists the caps that are set, the run cap first.
func (e *Engine) capsSet() []cappedSum {
	var set []cappedSum

	if run := e.runCap(); run.limit > 0 {
		set = append(set, cappedSum{run, e.ownSpend})
	}

	if tree := e.treeCap(); tree.limit > 0 {
		set = append(set, cappedSum{tree, e.treeSpend})
	}

	if week := e.weekCap(); week.limit > 0 {
		set = append(set, cappedSum{week, e.weekSpend})
	}

	return set
}

// settledSum reads the sum of a cap for the run, with the cost of the free models settled, and the executions of it that hold no cost in the ledger.
func (e *Engine) settledSum(c cappedSum, run string) (agent.Spend, []ledger.Unpriced, error) {
	spent, unpriced, err := c.sum(run)
	if err != nil {
		return agent.Spend{}, nil, err
	}

	spent, err = e.settleFree(spent, unpriced)

	return spent, unpriced, err
}

// settleFree clears the unknown mark of the sum of a cap when each of its executions with no cost ran a model that the config declares free.
// It writes nothing, so a declaration that is removed makes the cost unknown again.
func (e *Engine) settleFree(spent agent.Spend, unpriced []ledger.Unpriced) (agent.Spend, error) {
	if spent.Unreadable || len(unpriced) == 0 {
		return spent, nil
	}

	free, err := e.allFree(unpriced)
	spent.Unknown = spent.Unknown && !free

	return spent, err
}

// recordsByRun returns the reader of the step records of a run. It reads each run once, however often it is asked for it.
func (e *Engine) recordsByRun() func(run string) ([]dbos.StepInfo, error) {
	read := map[string][]dbos.StepInfo{}

	return func(run string) ([]dbos.StepInfo, error) {
		if records, held := read[run]; held {
			return records, nil
		}

		records, err := dbos.GetWorkflowSteps(e.store().flow, run, dbos.WithStepsLoadOutput(true))
		if err != nil {
			return nil, fmt.Errorf("read the steps of %s: %w", run, err)
		}

		read[run] = records

		return records, nil
	}
}

// allFree says whether each of the executions ran a model that the config declares free.
func (e *Engine) allFree(unpriced []ledger.Unpriced) (bool, error) {
	recordsOf := e.recordsByRun()

	for _, row := range unpriced {
		records, err := recordsOf(row.Run)
		if err != nil {
			return false, err
		}

		if !e.ranFree(records, row) {
			return false, nil
		}
	}

	return true, nil
}

// ranFree says whether the records of the run of an execution prove that it ran a free model: the render step of its call ended before the execution started and names one.
// A render that ran again after the execution can name another model, a render with no end time has no known place in time, and a run whose records are deleted proves nothing.
func (e *Engine) ranFree(records []dbos.StepInfo, row ledger.Unpriced) bool {
	render := strings.TrimSuffix(row.Name, ledger.RerunMark) + renderSub

	return slices.ContainsFunc(records, func(record dbos.StepInfo) bool {
		return record.StepName == render && !record.CompletedAt.IsZero() && !record.CompletedAt.After(row.At) && e.freeModels[textOf(recordedOutputs(record)[recordedModel])]
	})
}

// ownSpend sums the recorded cost of the item run id, the failed runs that a resume kept and the executions that no record counts included, and lists the executions with no cost that can clear it.
// The list is empty when a call with an unknown cost has no execution in the ledger, so a ledger that lost rows cannot clear the cost.
func (e *Engine) ownSpend(id string) (agent.Spend, []ledger.Unpriced, error) {
	held, lost, err := e.readSpend(id)
	if err != nil {
		return agent.Spend{}, nil, err
	}

	lines := withFailedRuns(stepLines(e.store().registry, held.steps, "", false, time.Time{}), held.failed)

	spent := linesSpend(lines).Plus(ledgerSpend(ledger.SumOf(lost)))
	if !spent.Unknown {
		return spent, nil, nil
	}

	unpriced, err := e.unpricedOfChain(id)
	if !eachUnknownHasRow(lines, unpriced) {
		unpriced = nil
	}

	return spent, unpriced, err
}

// eachUnknownHasRow says whether each call with an unknown cost has an execution with no cost in the list.
func eachUnknownHasRow(lines []StepLine, unpriced []ledger.Unpriced) bool {
	held := map[string]bool{}
	for _, row := range unpriced {
		held[strings.TrimSuffix(row.Name, ledger.RerunMark)] = true
	}

	return !slices.ContainsFunc(lines, func(line StepLine) bool { return line.Unknown && !held[line.Name] })
}

// unpricedOfChain lists the executions with no cost of the run and of each run that it was forked from, up to the first run. A fork copies the records of its origin, and no row of the ledger.
// The walk ends at a run that the store does not hold. Its executions have no records to prove a model, and the calls copied from it have no execution here, so the unknown cost stays.
func (e *Engine) unpricedOfChain(id string) ([]ledger.Unpriced, error) {
	var all []ledger.Unpriced

	for run := id; run != ""; {
		origin, err := e.originOf(run)
		if err != nil {
			return nil, err
		}

		unpriced, err := e.ledger.UnpricedOfRun(e.ctx, run)
		if err != nil {
			return nil, err
		}

		all, run = append(all, unpriced...), origin
	}

	return all, nil
}

// originOf returns the run that the run was forked from, or "" when it is no fork or the store does not hold it.
func (e *Engine) originOf(run string) (string, error) {
	rows, err := e.store().List(dbos.WithFilterWorkflowIDs(run))
	if err != nil {
		return "", fmt.Errorf("read the run %s: %w", run, err)
	}

	if len(rows) == 0 {
		return "", nil
	}

	return rows[0].ForkedFrom, nil
}

// overCap is the stop of an agent step that may not start under a cap, or nil when it may. A sum that holds a cost that cannot be read fails the step instead:
// the cap cannot be checked against it.
func overCap(name string, c capLimit, spent agent.Spend) (*CapStop, error) {
	switch {
	case spent.Unreadable:
		return nil, fmt.Errorf("the agent step %s does not start: the cap for %s is $%s, but a recorded cost of an earlier agent step cannot be read, "+
			"so the cap cannot be checked. Repair or remove that record, or set %s (or %s) to 0 for no cap", name, c.subject, dollars(c.limit), c.key, c.env)
	case spent.Cost < c.limit:
		return nil, nil //nolint:nilnil // no stop is the answer: the step may start
	}

	return &CapStop{Scope: c.scope, Cap: c.limit, Spent: spent.Cost, Note: fmt.Sprintf("the agent step %s waits: the cap for %s is $%s and the agent steps of %s spent $%s. "+
		"The cap is checked when a step starts, so the last step can pass it by its own cost. "+
		"Raise %s (or %s) and restart beehest, or set it to 0 for no cap", name, c.subject, dollars(c.limit), c.spenders, dollars(spent.Cost)+spendMarks(spent), c.key, c.env)}, nil
}

// unreported is an earlier agent step that ended before it reported its cost, with the reason in words. The reason is empty when no step ended so.
type unreported struct {
	ledger.Unpriced

	why string
}

// firstUnreported returns the first of the executions that a stop or a crash of the engine ended, or else the first one that stopped at its context cap.
// Only the records of a run prove a stop at the context cap, so a run whose records are deleted or cannot be read proves none.
func (e *Engine) firstUnreported(unpriced []ledger.Unpriced) unreported {
	if at := slices.IndexFunc(unpriced, func(row ledger.Unpriced) bool { return row.Lost }); at >= 0 {
		return unreported{unpriced[at], "beehest stopped while that step ran"}
	}

	recordsOf := e.recordsByRun()

	for _, row := range unpriced {
		records, err := recordsOf(row.Run)
		if err == nil && slices.ContainsFunc(stepLines(e.store().registry, records, "", false, time.Time{}), func(line StepLine) bool {
			return line.Name == strings.TrimSuffix(row.Name, ledger.RerunMark) && line.Unknown && line.Stop == string(agent.StopContext)
		}) {
			return unreported{row, "That step stopped at its context cap"}
		}
	}

	return unreported{}
}

// unknownCost is the refusal of an agent step under the caps whose sums hold an unknown cost, or nil for no cap. It names each cap, because a cap that stays set refuses the step again,
// and the step that ended before it reported its cost, or else the price of the model. A price does not help after such a step, because beehest does not price a run that it ended.
func unknownCost(name string, held []capLimit, ended unreported) error {
	if len(held) == 0 {
		return nil
	}

	limits, settings := capWords(held)

	if ended.why != "" {
		return fmt.Errorf("the agent step %s does not start: %s, but the cost is unknown for the earlier agent step %s of run %s. "+
			"%s, and the step had no cost cap, so the cap cannot be checked. "+
			"To go on past this step, set %s to 0 for no cap, restart beehest and run beehest resume for the item. "+
			"Also set max_budget_usd in agents() of runners.star or in the agent() call: a step that stops after that counts at that cap",
			name, limits, strings.TrimSuffix(ended.Name, ledger.RerunMark), ended.Run, ended.why, settings)
	}

	return fmt.Errorf("the agent step %s does not start: %s, but the cost is unknown for an earlier agent step "+
		"(its model has no price), so the cap cannot be checked. "+
		"Declare the price of the model with price() in runners.star and restart beehest, or set %s to 0 for no cap. "+
		"A price of 0 also covers earlier steps of that model; any other price covers steps that start after the restart", name, limits, settings)
}

// capWords returns the limits of the caps and their settings, each as one list for a message.
func capWords(held []capLimit) (limits, settings string) {
	caps, keys := make([]string, 0, len(held)), make([]string, 0, len(held))
	for _, c := range held {
		caps = append(caps, "the cap for "+c.subject+" is $"+dollars(c.limit))
		keys = append(keys, c.key+" (or "+c.env+")")
	}

	return strings.Join(caps, " and "), strings.Join(keys, " and ")
}

// treeSpend sums the cost of every agent execution of the item tree of the run id. It reads the ledger, which the retention of the runs never touches.
func (e *Engine) treeSpend(id string) (agent.Spend, []ledger.Unpriced, error) {
	// The reads go through the context of the engine, not the one of the run: a library call on the context of a run records a step of its own.
	root, err := rootRun(e.store(), id)
	if err != nil {
		return agent.Spend{}, nil, err
	}

	sum, err := e.ledger.TreeSpend(e.ctx, root)

	return ledgerSpend(sum), sum.Unpriced, err
}

// treeRoot is the root run of the item tree of the run of ctx.
func (e *Engine) treeRoot(ctx dbos.Context, item string) (string, error) {
	id, err := dbos.GetWorkflowID(ctx)
	if err != nil {
		return "", fmt.Errorf("read the id of the run of item %s: %w", item, err)
	}

	// The reads go through the context of the engine, not the one of the run: a library call on the context of a run records a step of its own.
	return rootRun(e.store(), id)
}

// runAndBelowSpend sums the cost of a run and of every item run below it.
func runAndBelowSpend(ctx storeView, id string) (agent.Spend, error) {
	var spent agent.Spend

	err := walkTree(ctx, id, dbos.WithStepsLoadOutput(true), func(run string, records []dbos.StepInfo) error {
		own, err := recordsSpend(ctx, run, records)
		spent = spent.Plus(own)

		return err
	})

	return spent, err
}

// walkTree passes a run and its step records, and then each item run below it with its step records, to fold. It is the one walk of an item tree:
// the sum of the tree cap and the count of the host losses both fold over it. load says whether the records hold the outputs of the steps.
// A read that fails, or a fold that fails, ends the walk with its error.
func walkTree(ctx storeView, id string, load dbos.GetWorkflowStepsOption, fold func(run string, records []dbos.StepInfo) error) error {
	records, err := dbos.GetWorkflowSteps(ctx.flow, id, load)
	if err != nil {
		return fmt.Errorf("read the steps of %s: %w", id, err)
	}

	if err := fold(id, records); err != nil {
		return err
	}

	return walkBelow(ctx, id, load, fold)
}

// walkBelow walks each item run that a run spawned, with walkTree.
func walkBelow(ctx storeView, id string, load dbos.GetWorkflowStepsOption, fold func(run string, records []dbos.StepInfo) error) error {
	children, err := itemRuns(ctx, dbos.WithFilterParentWorkflowID(id))
	if err != nil {
		return err
	}

	for _, child := range children {
		if err := walkTree(ctx, child.ID, load, fold); err != nil {
			return err
		}
	}

	return nil
}

// recordsSpend sums the cost of the step records of a run and of the failed runs that the run holds.
func recordsSpend(ctx storeView, id string, records []dbos.StepInfo) (agent.Spend, error) {
	lines, err := runLines(ctx, id, records, "", false, time.Time{})
	if err != nil {
		return agent.Spend{}, err
	}

	return linesSpend(lines), nil
}

// linesSpend sums the cost of the lines.
func linesSpend(lines []StepLine) agent.Spend {
	var spent agent.Spend

	for _, line := range lines {
		spent = spent.Plus(line.Spend)
	}

	return spent
}

// sessionRecord is the session that a record of an agent call holds: the read of a finished run holds it in its outputs, and the limit record holds it itself.
type sessionRecord struct {
	Session string `json:"session"`
	Outputs struct {
		Session string `json:"session"`
	} `json:"outputs"`
}

// recordedCost sums the dollars of the records that name the session. The reader of the step lines takes the cost of each record, so the sum holds no cost that the run cap leaves out.
func recordedCost(records []dbos.StepInfo, session string) float64 {
	var held StepLine

	for _, record := range records {
		decodeThen(record.Output, func(names sessionRecord) {
			if session == cmp.Or(names.Session, names.Outputs.Session) {
				held.absorb(record)
			}
		})
	}

	return held.Cost
}

// weekWindow is the span that the week cap counts back from the time of the check.
const weekWindow = 7 * 24 * time.Hour

// weekSpend sums the cost of every agent execution that started inside the last week, for all items. It reads the ledger, which the retention of the runs never touches.
// The run id is not read: the week cap is one sum for all items.
func (e *Engine) weekSpend(string) (agent.Spend, []ledger.Unpriced, error) {
	sum, err := e.ledger.SpendSince(e.ctx, e.deps.Clock.wall().Add(-weekWindow))

	return ledgerSpend(sum), sum.Unpriced, err
}

// itemRuns lists the item runs that match the filters. With no filter it lists every item run of the store.
func itemRuns(ctx storeView, filters ...dbos.ListWorkflowsOption) ([]dbos.WorkflowStatus, error) {
	rows, err := ctx.List(append(filters, dbos.WithFilterName(itemName))...)
	if err != nil {
		return nil, fmt.Errorf("list the item runs: %w", err)
	}

	return rows, nil
}

// rootRun climbs from a run to the highest item run above it. A run that no run spawned is its own root.
func rootRun(ctx storeView, id string) (string, error) {
	for {
		rows, err := itemRuns(ctx, dbos.WithFilterWorkflowIDs(id))
		if err != nil || len(rows) == 0 || rows[0].ParentWorkflowID == "" {
			return id, err
		}

		above, err := itemRuns(ctx, dbos.WithFilterWorkflowIDs(rows[0].ParentWorkflowID))
		if err != nil || len(above) == 0 {
			return id, err
		}

		id = above[0].ID
	}
}
