package workflow

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
)

// The names of the builtins that the signature table, the table of result fields and the list of builtins all use.
const (
	commandName = "command"
	envName     = "env"
	factsName   = "facts"
	gateName    = "gate"

	earlierCallsName = "earlier_calls"
	earlierReadsName = "earlier_reads"
	patchedName      = "patched"
	writeName        = "write"

	hostTeardownName     = "host_teardown"
	hostUpName           = "host_up"
	leaseReleaseName     = "lease_release"
	leaseTakeName        = "lease_take"
	reasonField          = "reason"
	stateField           = "state"
	headField            = "head"
	branchField          = "branch"
	movedField           = "moved"
	deferredField        = "deferred"
	waitName             = "wait"
	sleepName            = "sleep"
	mergeName            = "merge"
	handOffName          = "hand_off"
	preflightName        = "preflight"
	itemListName         = "item_list"
	prListName           = "pr_list"
	prMergedName         = "pr_merged"
	runReadName          = "run_read"
	itemCommentName      = "item_comment"
	itemCreateName       = "item_create"
	itemReadName         = "item_read"
	itemStatusName       = "item_status"
	baseTipName          = "base_tip"
	landingProofName     = "landing_proof"
	issueStateName       = "issue_state"
	prClosingName        = "pr_closing"
	prCommentName        = "pr_comment"
	prReviewName         = "pr_review"
	prOpenName           = "pr_open"
	prStateName          = "pr_state"
	prFetchName          = "pr_fetch"
	pushName             = "push"
	pushTagName          = "push_tag"
	prHistoryName        = "pr_history"
	prFeedbackName       = "pr_feedback"
	prChecksName         = "pr_checks"
	prThreadResolveName  = "pr_thread_resolve"
	ciSweepName          = "ci_sweep"
	prEditName           = "pr_edit"
	issueEditName        = "issue_edit"
	prReadName           = "pr_read"
	remoteBranchName     = "remote_branch"
	issueAssigneesName   = "issue_assignees"
	itemStopName         = "item_stop"
	prTakeName           = "pr_take"
	roundSyncName        = "round_sync"
	roundLandName        = "round_land"
	roundCutName         = "round_cut"
	roundIntegrationName = "integration_pull"
	roundPassName        = "round_pass"
	nextPassName         = "next_pass"
	numberField          = "number"
	statusField          = "status"
	attemptsField        = "attempts"
	foundField           = "found"
	errorField           = "error"
	changedField         = "changed"
)

// resultFields holds the fields of the struct that each builtin returns. The run builds the fields of each result in one function per builtin,
// and a test of the run compares the fields of each function with this table, so a field added to one and not to the other fails a test.
// A step that the run recorded before a change still builds its struct from the recorded fields, so the run does not enforce the table.
// env and now return text, struct takes any field and json is a module, so none of them is listed. The fields of an agent that its outputs declare
// come in addition to the fields listed here.
func resultFields() map[string][]string {
	fields := map[string][]string{
		agentName:        {"text", "session", "transcript", "head_sha", "violations", "stop", "cost_usd", "cost_estimated", "cost_unknown", "input_tokens", "cached_input_tokens", "output_tokens", "reasoning_tokens", "rewrote", "committed", "skills", "commit_subject", "commit_body", "uncommitted"},
		commandName:      {"stdout", "stderr", "rc", attemptsField, errorField},
		earlierCallsName: {"count"},
		hostTeardownName: {"down", reasonField},
		hostUpName:       {"started", "host", deferredField},
		preflightName:    {"ok", "stop", "code", reasonField},
		itemListName:     {ItemsKeyword},
		prListName:       {pullsResult},
		prMergedName:     {pullsResult},
		runReadName:      {runsResult, "free"},
		sleepName:        {"slept"},
		waitName:         {"answer", "answers", "timed_out", "verified"},
		writeName:        {"stdout", "stderr", "rc", "key", "skipped", attemptsField},
	}
	for _, group := range []map[string][]string{leaseResultFields(), swarmResultFields(), earlierResultFields(), fetchResultFields(), gateResultFields(), trackerResultFields(), stopResultFields(), threadResultFields(), factsResultFields(), inboxResultFields(), streamResultFields(), roundResultFields()} {
		maps.Copy(fields, group)
	}

	return fields
}

// AgentLineFields are the fields of the result of an agent call that are lists of lines, each made from one recorded text.
func AgentLineFields() []string { return []string{"violations", "uncommitted"} }

// ListFields are the result fields of the builtin that the editor stubs type as a list.
func ListFields(builtin string) []string {
	if builtin != agentName {
		return nil
	}

	return append(AgentLineFields(), "skills")
}

// runsResult is the result field that lists runs, and pullsResult the one that lists pull requests.
const (
	runsResult  = "runs"
	pullsResult = "pulls"
)

// leaseResultFields holds the fields of the builtins that take and free a named lease.
func leaseResultFields() map[string][]string {
	return map[string][]string{leaseReleaseName: {"released"}, leaseTakeName: {"acquired"}}
}

// swarmResultFields holds the fields of the builtins that start child runs, wait for them and cancel them.
func swarmResultFields() map[string][]string {
	return map[string][]string{
		spawnName: {runsResult}, gatherName: {"results"}, cancelName: {CancelledField}, firstOfName: {"kind", "run", "outcome", "runs", "message"},
		mergeName: mergeFields(), handOffName: handOffFields(),
	}
}

// mergeFields are the fields of the result of merge: the members that landed, were refused or were deferred, the members after a refusal,
// whether the fold was not the gated union and why, and the base tip after the call.
func mergeFields() []string {
	return []string{"merged", "rejected", deferredField, "rest", movedField, reasonField, "tip"}
}

// earlierResultFields holds the fields of the builtins that read the steps of earlier runs.
func earlierResultFields() map[string][]string {
	return map[string][]string{earlierReadsName: {"reads"}}
}

// fetchResultFields holds the fields of pr_fetch, which fetches the head of a pull request.
func fetchResultFields() map[string][]string {
	return map[string][]string{prFetchName: {headField}}
}

// gateResultFields holds the fields of the gate builtin.
func gateResultFields() map[string][]string {
	return map[string][]string{
		gateName: {"passed", headField, treeKeyword, "report", "steps", "required", "host_loss", "host_losses", "step", "failure"},
	}
}

// factsResultFields holds the fields of the struct that facts returns.
func factsResultFields() map[string][]string {
	return map[string][]string{factsName: {"repo", "source", "forge", "tracker", "base_branch", "gate", "gate_steps", "build_host", "vars", "runners"}}
}

// trackerResultFields holds the fields of the builtins that write the tracker, the pull request or its branch, and of pr_state and pr_history, which read pull requests.
func trackerResultFields() map[string][]string {
	return map[string][]string{
		baseTipName:        {"commit", "refused", treeKeyword},
		landingProofName:   {"unproven"},
		issueStateName:     {stateField, foundField, errorField},
		itemCommentName:    {"id"},
		itemCreateName:     {"id", "created", errorField},
		itemReadName:       {foundField, "id", "fields", "comments", "parent", "foreign"},
		itemStatusName:     {"id", statusField},
		prClosingName:      {foundField, "issues", "forge", errorField},
		prCommentName:      {numberField, errorField},
		prReviewName:       {numberField, errorField},
		prOpenName:         {numberField, "created", "stack"},
		prStateName:        {stateField},
		pushName:           {headField, branchField},
		pushTagName:        {"tag", headField},
		prHistoryName:      {pullsResult},
		prReadName:         {foundField, numberField, stateField, headField, "draft", "labels", "author", "assignees", "reviewers", "links", "unread"},
		remoteBranchName:   {branchField, foundField, "sha", "held", "unread"},
		issueAssigneesName: {"assignees"},
	}
}

// stopResultFields holds the fields of item_stop.
func stopResultFields() map[string][]string {
	return map[string][]string{itemStopName: {"recorded"}}
}

// threadResultFields holds the fields of the builtins that read and resolve the review threads of a pull request.
func threadResultFields() map[string][]string {
	return map[string][]string{
		issueEditName:       {numberField, changedField, "labels", "milestone", "added", "removed", "old_milestone", errorField},
		prChecksName:        {numberField, headField, stateField, movedField, "total", "passed", "failed", "pending", "skipped", "missing", "checks"},
		prEditName:          {numberField, changedField, "title", "body", "old_title", "old_body", errorField},
		prFeedbackName:      {foundField, numberField, "threads", "reviews", "omitted", "unresolved"},
		prThreadResolveName: {numberField, "resolved", changedField, errorField},
		ciSweepName:         {"cancelled", "rerun", errorField}, //nolint:misspell // the field name that the workflows read
	}
}

// roundResultFields holds the fields of the builtins that write the forge for a round: the sync of the trunk, the landing of a sync, the cut of the next round,
// the integration pull request and the take of a pull request, and of the builtins that read and chain the passes of a round.
func roundResultFields() map[string][]string {
	sync := []string{stateField, branchField, "source", numberField, headField, "base_tip", reasonField}

	return map[string][]string{
		roundSyncName:        sync,
		roundLandName:        sync,
		roundCutName:         {"lines"},
		roundIntegrationName: {numberField, stateField, errorField},
		prTakeName:           {"code", "lines", "pr"},
		roundPassName:        {"round", numberField, "id", "held", "seen", "acked", "posted", runsResult},
		nextPassName:         {"id"},
	}
}

// ResultFields returns the fields that a builtin always returns, and false for a builtin whose result has no fixed fields.
func ResultFields(builtin string) ([]string, bool) {
	fields, ok := resultFields()[builtin]

	return slices.Clone(fields), ok
}

// Results lists the builtins that have result fields.
func Results() []string {
	names := make([]string, 0, len(resultFields()))
	for name := range resultFields() {
		names = append(names, name)
	}

	slices.Sort(names)

	return names
}

// bound is what the check knows about the names that one function binds: how many times each is bound, and the builtin call that
// a name is bound to when it is bound by `name = builtin(...)`.
type bound struct {
	// table is the set of builtins that the file may call, with their result fields.
	table Table
	count map[string]int
	calls map[string]*syntax.CallExpr
	item  string
	// shadowed are the names that the file binds at the top level.
	shadowed []string
}

// itemFunctions lists the functions of the workflow file that the run calls with an item: main, finish and each literal entry of a spawn call.
func (g *graph) itemFunctions() []string {
	names := []string{"main", "finish"}
	for _, ref := range g.entries {
		names = append(names, ref.name)
	}

	return names
}

// markItem keeps the name of the first parameter of a function in itemFunctions as the item, when the function binds it once.
func (h *bound) markItem(def *syntax.DefStmt, itemFunctions []string) {
	if len(def.Params) == 0 || !slices.Contains(itemFunctions, def.Name.Name) {
		return
	}

	if id, ok := def.Params[0].(*syntax.Ident); ok && h.count[id.Name] == 1 {
		h.item = id.Name
	}
}

// results checks each `name.field` of a top-level function against the fields of the builtin that the name holds. A name counts only when the
// function binds it once, as `name = builtin(...)`, so a name that is reassigned, a parameter, a loop variable or a value from another call is left to the run.
// A name that a nested function binds again counts as bound twice.
//
// The first parameter of each function in itemFunctions holds the item. It counts under the same rule, and its fields are the item fields of the tracker.
func (g *graph) results(parsed *syntax.File, itemFunctions []string) {
	shadowed := definedNames(parsed)

	for _, stmt := range parsed.Stmts {
		def, ok := stmt.(*syntax.DefStmt)
		if !ok {
			continue
		}

		held := holds(g.table, def, shadowed)
		held.markItem(def, itemFunctions)
		g.fields(def, held)
	}
}

// fields checks each `name.field` of a function.
func (g *graph) fields(def *syntax.DefStmt, held bound) {
	syntax.Walk(def, func(n syntax.Node) bool {
		if dot, isDot := n.(*syntax.DotExpr); isDot {
			g.field(dot, held)
		}

		return true
	})
}

// callee is the name of the function that a call names, or the empty text when the call names something else.
func callee(call *syntax.CallExpr) string {
	if fn, ok := call.Fn.(*syntax.Ident); ok {
		return fn.Name
	}

	return ""
}

// holds finds the builtin call that each name of the function holds. A builtin whose name the function or the file binds is not the builtin.
func holds(table Table, def *syntax.DefStmt, shadowed []string) bound {
	held := bound{table: table, count: map[string]int{}, calls: map[string]*syntax.CallExpr{}, shadowed: shadowed}

	for _, param := range def.Params {
		held.names(param)
	}

	for _, stmt := range def.Body {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			held.bind(n)

			return true
		})
	}

	held.prune(shadowed)

	return held
}

// prune forgets a name that is bound more than once, and a call of a name that the function or the file binds.
func (h bound) prune(shadowed []string) {
	for name, call := range h.calls {
		if h.count[name] != 1 || h.count[callee(call)] > 0 || slices.Contains(shadowed, callee(call)) {
			delete(h.calls, name)
		}
	}
}

// names counts each identifier of an expression as a binding: an assignment target, a loop variable, or a parameter of a def or a lambda.
func (h bound) names(expr syntax.Expr) {
	syntax.Walk(expr, func(n syntax.Node) bool {
		if id, ok := n.(*syntax.Ident); ok {
			h.count[id.Name]++
		}

		return true
	})
}

// bind counts the names that a node binds, and keeps the call of `name = builtin(...)`.
func (h bound) bind(n syntax.Node) {
	switch s := n.(type) {
	case *syntax.AssignStmt:
		h.names(s.LHS)
		h.assigned(s)
	case *syntax.ForStmt:
		h.names(s.Vars)
	case *syntax.ForClause:
		h.names(s.Vars)
	case *syntax.DefStmt:
		h.count[s.Name.Name]++

		for _, param := range s.Params {
			h.names(param)
		}
	case *syntax.LambdaExpr:
		for _, param := range s.Params {
			h.names(param)
		}
	}
}

// assigned keeps the call of `name = builtin(...)`.
func (h bound) assigned(s *syntax.AssignStmt) {
	id, isName := s.LHS.(*syntax.Ident)

	call, isCall := s.RHS.(*syntax.CallExpr)
	if !isName || !isCall || s.Op != syntax.EQ {
		return
	}

	if _, builtin := h.table.ResultFields(callee(call)); builtin {
		h.calls[id.Name] = call
	}
}

// field reports `name.field` when name holds the result of a builtin and the result has no such field. It reports `builtin(...).field` the same way.
func (g *graph) field(dot *syntax.DotExpr, held bound) {
	if call, direct := dot.X.(*syntax.CallExpr); direct {
		g.directField(dot, call, held)

		return
	}

	id, ok := dot.X.(*syntax.Ident)
	if !ok {
		return
	}

	if id.Name == held.item {
		g.itemField(dot)

		return
	}

	if call, found := held.calls[id.Name]; found {
		g.resultField(dot, call)
	}
}

// directField reports `builtin(...).field` when the call names a builtin that the function and the file do not bind.
func (g *graph) directField(dot *syntax.DotExpr, call *syntax.CallExpr, held bound) {
	name := callee(call)
	if _, builtin := g.table.ResultFields(name); builtin && held.count[name] == 0 && !slices.Contains(held.shadowed, name) {
		g.resultField(dot, call)
	}
}

// resultField reports `name.field` when the result of the call has no such field.
func (g *graph) resultField(dot *syntax.DotExpr, call *syntax.CallExpr) {
	fields, known := g.callFields(call)
	if !known || slices.Contains(fields, dot.Name.Name) {
		return
	}

	g.report(placeOf(dot.Name.NamePos), fmt.Sprintf("%s is not a field of the result of %s. It has: %s.", dot.Name.Name, callee(call), strings.Join(fields, ", ")))
}

// itemField reports `item.name` when the item has no such field.
func (g *graph) itemField(dot *syntax.DotExpr) {
	if fields := model.ItemFields(); !slices.Contains(fields, dot.Name.Name) {
		g.report(placeOf(dot.Name.NamePos), fmt.Sprintf("%s is not a field of the item. It has: %s.", dot.Name.Name, strings.Join(fields, ", ")))
	}
}

// callFields lists the fields of the result of one call. An agent has the fields of its literal outputs as well. It is false for an agent whose
// outputs the check cannot read: a value that is not a list of text literals, or a call that passes *args or **kwargs. The check then leaves
// the fields of that agent to the run.
func (g *graph) callFields(call *syntax.CallExpr) ([]string, bool) {
	fields, _ := g.table.ResultFields(callee(call))
	if callee(call) != agentName {
		return fields, true
	}

	declared, known := declaredOutputs(call)

	return append(fields, declared...), known
}

// members returns the members of a list or a tuple, with the parentheses of a tuple removed. It is false for any other expression.
func members(value syntax.Expr) ([]syntax.Expr, bool) {
	for paren, ok := value.(*syntax.ParenExpr); ok; paren, ok = value.(*syntax.ParenExpr) {
		value = paren.X
	}

	switch list := value.(type) {
	case *syntax.ListExpr:
		return list.List, true
	case *syntax.TupleExpr:
		return list.List, true
	}

	return nil, false
}

// declaredOutputs lists the literal names in the outputs of an agent call. It is false when the call passes *args or **kwargs, or when
// outputs is anything but a list or a tuple of text literals, or a dict with text literal keys.
func declaredOutputs(call *syntax.CallExpr) ([]string, bool) {
	if splat(call) {
		return nil, false
	}

	params, _ := Signature(agentName)
	value := argument(call, "outputs", slices.IndexFunc(params, func(p Param) bool { return p.Name == "outputs" }))

	if value == nil {
		return nil, true
	}

	items, ok := outputItems(value)
	if !ok {
		return nil, false
	}

	return texts(items)
}

// outputItems returns the expressions that name the outputs: the members of a list or a tuple, or the keys of a dict.
func outputItems(value syntax.Expr) ([]syntax.Expr, bool) {
	if items, ok := members(value); ok {
		return items, true
	}

	return dictKeys(value)
}

// dictKeys returns the keys of a dict expression, with the parentheses removed. It is false for any other expression.
func dictKeys(value syntax.Expr) ([]syntax.Expr, bool) {
	for paren, ok := value.(*syntax.ParenExpr); ok; paren, ok = value.(*syntax.ParenExpr) {
		value = paren.X
	}

	dict, isDict := value.(*syntax.DictExpr)
	if !isDict {
		return nil, false
	}

	keys := make([]syntax.Expr, 0, len(dict.List))

	for _, expr := range dict.List {
		if entry, isEntry := expr.(*syntax.DictEntry); isEntry {
			keys = append(keys, entry.Key)
		}
	}

	return keys, true
}

// texts reads each expression as a text literal. It is false when one is not.
func texts(items []syntax.Expr) ([]string, bool) {
	var names []string

	for _, item := range items {
		text, isText := literal(item)
		if !isText {
			return nil, false
		}

		names = append(names, text)
	}

	return names, true
}

// handOffFields are the fields of the result of a list of pull requests: the result of hand_off and of merge with `prs`. A merge with `member` returns merged as a bool, with status, reason, tree and commit.
func handOffFields() []string {
	return []string{"merged", "rejected", deferredField, "tip", treeKeyword, "gates", "findings", "note", "unproven", movedField, "host_loss", "host_losses"}
}
