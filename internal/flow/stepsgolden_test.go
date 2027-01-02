package flow

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

// moduleRegistry is the registry that an engine builds from the module of this package.
func moduleRegistry(t *testing.T) step.Registry {
	t.Helper()

	registry, err := step.NewRegistry([]step.Module{StepModule()})
	require.NoError(t, err)

	return registry
}

// moduleChecker is the checker that an engine builds from the module of this package.
func moduleChecker(t *testing.T) workflow.Checker {
	t.Helper()

	return workflow.NewChecker(moduleRegistry(t).Table())
}

// resultShape lists every builtin that has result fields with its sorted fields, one line each. It reads the table of the workflow package,
// so a builtin added to the table is in the shape at once and cannot be left out of the golden data.
func resultShape(t *testing.T) []string {
	t.Helper()

	var lines []string

	for _, name := range workflow.Results() {
		lines = append(lines, name+": "+strings.Join(tableOf(t, name), ","))
	}

	return lines
}

// goldenShapes holds the shape of the recorded results. The key is stepsVersion, the single version that came before the modules.
// A change to a builtin or to a result field is a change to what a run records: bump the version of the module that owns the kind in moduleTable
// (stepmodules.go) and update the shape. A later change re-keys these goldens for each module; until then the key stays star30.
var goldenShapes = map[string][]string{
	"star30": {
		"agent: cached_input_tokens,commit_body,commit_subject,committed,cost_estimated,cost_unknown,cost_usd,head_sha,input_tokens,output_tokens,reasoning_tokens,rewrote,session,skills,stop,text,transcript,uncommitted,violations",
		"base_tip: commit,refused,tree",
		"cancel: " + workflow.CancelledField,
		"ci_sweep: cancelled,error,rerun", //nolint:misspell // the field name that the workflows read
		"command: attempts,error,rc,stderr,stdout",
		"earlier_calls: count",
		"earlier_reads: reads",
		"facts: base_branch,build_host,forge,gate,gate_steps,repo,runners,source,tracker,vars",
		"first_of: kind,message,outcome,run,runs",
		"gate: failure,head,host_loss,host_losses,passed,report,required,step,steps,tree",
		"gather: results",
		"hand_off: deferred,findings,gates,host_loss,host_losses,merged,moved,note,rejected,tip,tree,unproven",
		"host_teardown: down,reason",
		"host_up: deferred,host,started",
		"integration_pull: error,number,state",
		"issue_assignees: assignees",
		"issue_edit: added,changed,error,labels,milestone,number,old_milestone,removed",
		"issue_state: error,found,state",
		"item_comment: id",
		"item_create: created,error,id",
		"item_list: items",
		"item_read: comments,fields,foreign,found,id,parent",
		"item_status: id,status",
		"item_stop: recorded",
		"landing_proof: unproven",
		"lease_release: released",
		"lease_take: acquired",
		"merge: deferred,merged,moved,reason,rejected,rest,tip",
		"next_pass: id",
		"pr_checks: checks,failed,head,missing,moved,number,passed,pending,skipped,state,total",
		"pr_closing: error,forge,found,issues",
		"pr_comment: error,number",
		"pr_edit: body,changed,error,number,old_body,old_title,title",
		"pr_feedback: found,number,omitted,reviews,threads,unresolved",
		"pr_fetch: head",
		"pr_history: pulls",
		"pr_list: pulls",
		"pr_merged: pulls",
		"pr_open: created,number,stack",
		"pr_read: assignees,author,draft,found,head,labels,links,number,reviewers,state,unread",
		"pr_review: error,number",
		"pr_state: state",
		"pr_take: code,lines,pr",
		"pr_thread_resolve: changed,error,number,resolved",
		"preflight: code,ok,reason,stop",
		"push: branch,head",
		"push_tag: head,tag",
		"recv: id,sender,timed_out,value",
		"remote_branch: branch,found,held,sha,unread",
		"round_cut: lines",
		"round_land: base_tip,branch,head,number,reason,source,state",
		"round_pass: acked,held,id,number,posted,round,runs,seen",
		"round_sync: base_tip,branch,head,number,reason,source,state",
		"run_read: free,runs",
		"send: id",
		"sleep: slept",
		"spawn: runs",
		"stream: ended,entries,next",
		"wait: answer,answers,timed_out,verified",
		"write: attempts,key,rc,skipped,stderr,stdout",
	},
}

func TestStepsVersion_TheShapeOfTheRecordedResultsIsTheGoldenShapeOfTheVersion(t *testing.T) {
	t.Parallel()

	golden, ok := goldenShapes[stepsVersion]
	require.True(t, ok, "the golden shapes have no entry for the key %s", stepsVersion)
	assert.Equal(t, golden, resultShape(t), "a builtin or a result field changed: bump the version of the module that owns it in moduleTable (stepmodules.go) and update the golden shape")
	assert.Len(t, goldenShapes, 1, "only the shape of the current version stays")
}

// goldenKinds holds the table of step kinds for each steps version, as the engine records them. The test needs no workflow to call a builtin:
// the table is the one the engine checks every step name against. A builtin with no result fields is in it too.
var goldenKinds = map[string][]string{
	"star30": {
		"agent", "base_tip", "cancel", "ci_sweep", "command", "earlier_calls", "earlier_reads", "env", "facts", "first_of", "gate", "gather", "host_teardown", "host_up", "integration_pull",
		"issue_assignees", "issue_edit", "issue_state", "item_comment", "item_create", "item_list", "item_read", "item_status", "item_stop", "landing_proof", "lease_release", "lease_take", "login", "next_pass", "now",
		"pr_checks", "pr_closing", "pr_comment", "pr_edit", "pr_feedback", "pr_fetch", "pr_history", "pr_list", "pr_merged", "pr_open", "pr_read", "pr_review", "pr_state", "pr_take", "pr_thread_resolve", "preflight", "progress", "publish", "push", "push_tag", "recv", "remote_branch", "round_cut", "round_land", "round_pass", "round_sync", "run_read", "send", "sleep", "spawn", "stream", "wait", "write",
	},
}

func TestStepsVersion_TheTableOfStepKindsIsTheGoldenTableOfTheVersion(t *testing.T) {
	t.Parallel()

	golden, ok := goldenKinds[stepsVersion]
	require.True(t, ok, "the golden step kinds have no entry for the key %s", stepsVersion)
	assert.Equal(t, golden, moduleRegistry(t).Kinds(), "a step kind changed: bump the version of the module that owns it in moduleTable (stepmodules.go) and update the golden table")
	assert.Len(t, goldenKinds, 1, "only the table of the current version stays")
}

func TestStepsVersion_EveryBuiltinWithResultFieldsRecordsUnderAKindOfTheTable(t *testing.T) {
	t.Parallel()

	for _, name := range workflow.Results() {
		if name == "merge" || name == handOffKeyword {
			continue // the steps of both are named batch:<name>.<kind> and the golden list of the steps of merge holds them
		}

		assert.Contains(t, moduleRegistry(t).Kinds(), name, "the builtin %s has result fields and no step kind", name)
	}
}

func TestStepsVersion_AStepOfAKindOutsideTheTableIsAFaultOfTheBuild(t *testing.T) {
	t.Parallel()

	kinds := moduleRegistry(t).Kinds()

	require.ErrorIs(t, checkStepKind(kinds, "pr_comment2"), errUnknownStepKind)
	require.NoError(t, checkStepKind(kinds, "pr_comment"))
}

func TestStepsVersion_EveryPathThatRecordsAStepRefusesAKindOutsideTheTable(t *testing.T) {
	t.Parallel()

	engine := idleEngine(t, newHarness(t))
	s := &script{e: engine, ctx: engine.ctx, counts: map[string]int{}, kinds: []string{"none"}}
	noop := func(context.Context) (string, error) { return "", nil }

	_, err := s.name("agent", "")
	require.ErrorIs(t, err, errUnknownStepKind)

	_, err = countedStep(s, "now", "", noop)
	require.ErrorIs(t, err, errUnknownStepKind)

	_, err = s.durable("facts", "", func(context.Context, string) (stepResult, error) { return stepResult{}, nil })
	require.ErrorIs(t, err, errUnknownStepKind)

	_, _, _, err = s.ready(&agentArgs{}, "")
	require.ErrorIs(t, err, errUnknownStepKind)

	_, _, err = s.writePlan(writeRaw{})
	require.ErrorIs(t, err, errUnknownStepKind)

	_, err = s.gather(starlark.NewBuiltin("gather", nil), starlark.Tuple{starlark.NewList(nil)}, []starlark.Tuple{{starlark.String(failureKeyword), starlark.String(failReturn)}})
	require.ErrorIs(t, err, errUnknownStepKind)

	assert.Empty(t, s.counts, "a refused kind counts no call")
}

// goldenRunnerFacts holds the fields of each entry of the runners field of the facts result. The shape above lists top-level fields only, so a nested field of a recorded result is pinned here.
var goldenRunnerFacts = []string{"loads_skills"}

func TestStepsVersion_TheEntryOfARunnerInTheRecordedFactsHoldsTheGoldenFields(t *testing.T) {
	t.Parallel()

	runners := runnerFacts(map[string]bool{"a": true})
	entry, ok := runners["a"].(map[string]any)
	require.True(t, ok, "the runners field holds a dict for each runner")

	var fields []string
	for name := range entry {
		fields = append(fields, name)
	}

	slices.Sort(fields)
	assert.Equal(t, goldenRunnerFacts, fields, "a field of the runners entry changed: bump the core module in stepmodules.go and update the golden fields")
}
