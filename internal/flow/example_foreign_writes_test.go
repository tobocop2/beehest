package flow

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// These tests run an item through the review loop of the example. Every agent answer holds foreignAgentMarker, as if the agent quoted the account that steered it,
// and the title and the body of the item hold foreignItemMarker. For a foreign item no write under the credential of the owner holds either marker. For an owner item the agent text still reaches the write.

// foreignAgentMarker is the text that the agents of the run quote from the other account.
const foreignAgentMarker = "AGENT-QUOTES-THE-OTHER-ACCOUNT"

// foreignItemMarker is in the title and the body of the item, as the other account wrote them.
const foreignItemMarker = "ITEM-TEXT-OF-THE-OTHER-ACCOUNT"

const foreignHoldNote = `{"question":"` + foreignAgentMarker + `","options":["` + foreignAgentMarker + ` one","` + foreignAgentMarker + ` two"],"recommendation":"` + foreignAgentMarker + `"}`

const foreignUncaused = `[{"id":"red-a","title":"` + foreignAgentMarker + `","body":"` + foreignAgentMarker + `","found":"` + foreignAgentMarker + `","severity":"P2","operator":false}]`

// foreignWriteRun is a rig of one scenario with its tracker writer and the workflow file.
type foreignWriteRun struct {
	rig    *agentRig
	writer *fakeWriter
	file   string
}

// foreignWriteCase is one writer of the example. fixed is the part of the fixed sentence that the writer posts for a foreign item.
type foreignWriteCase struct {
	name  string
	fixed string
	build func(t *testing.T) foreignWriteRun
}

func foreignWriteCases() []foreignWriteCase {
	withWriter := func(rig *agentRig, file string) foreignWriteRun {
		writer := newFakeWriter()
		rig.h.writer = writer

		return foreignWriteRun{rig: rig, writer: writer, file: file}
	}

	return []foreignWriteCase{
		{"a rejected review", "The review rejected the change", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, file := exampleRig(t, func(int) string { return "reject" })

			return withWriter(rig, file)
		}},
		{"an approval with the plan", "The plan is in the run record, not here", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, file := exampleRig(t, func(int) string { return "approve" })

			return withWriter(rig, file)
		}},
		{"an approval with wontfix findings", "The review accepted 1 findings as wontfix", func(t *testing.T) foreignWriteRun {
			t.Helper()

			findings := `[{"id":"","severity":"blocking","path":"a.go","text":"` + foreignAgentMarker + `"}]`
			rig, file := exampleRigWithFindings(t, changesThrough(1), findingsOf(map[int]string{1: findings}))
			wontfixOnTheFirstFix(rig, `[{"id":"f-1","reason":"`+foreignAgentMarker+`"}]`)

			return withWriter(rig, file)
		}},
		{"a hold note of the implement lane", "Needs the owner. The question", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, writer, file := holdingRigAnswered(t, "implement", foreignHoldNote, func(int) string { return "approve" }, designReviewLimit, "[]", false)

			return foreignWriteRun{rig: rig.agentRig, writer: writer, file: file}
		}},
		{"a hold note of a fix lane", "Needs the owner. The question", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, writer, file := holdingRigAnswered(t, "fix", foreignHoldNote, changesThrough(1), designReviewLimit, "[]", false)

			return foreignWriteRun{rig: rig.agentRig, writer: writer, file: file}
		}},
		{"a hold note of the domain audit", "Needs the owner. The question", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			rig.h.agents.audit = func(AgentRequest) (string, agent.Outcome) { return foreignAgentMarker, agent.OutcomeExited }

			return withWriter(rig, file)
		}},
		{"a design decision", "A design step decided on the mechanism", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"replace","reason":"`+foreignAgentMarker+`"}`)

			return withWriter(rig, file)
		}},
		{"an uncaused red", "The review loop left 1 findings open", func(t *testing.T) foreignWriteRun {
			t.Helper()

			base, file := exampleRig(t, approveAfter(1))
			rig, writer := uncausedRig(t, base, map[string]string{"implement": foreignUncaused})

			return foreignWriteRun{rig: rig.agentRig, writer: writer.fakeWriter, file: file}
		}},
		{"an older fault", "The review found 1 faults that the base has too", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, file := exampleRigWithFindings(t, changesThrough(1), findingsOf(map[int]string{1: severityFinding("", "pre-existing", foreignAgentMarker)}))

			return withWriter(rig, file)
		}},
		{"a hold note of the plan", "Needs the owner. The question", func(t *testing.T) foreignWriteRun {
			t.Helper()

			rig, writer, file := holdingRigAnswered(t, "plan", foreignHoldNote, func(int) string { return "approve" }, designReviewLimit, "[]", false)

			return foreignWriteRun{rig: rig.agentRig, writer: writer, file: file}
		}},
	}
}

// foreignWrites is every write of the run under the credential of the owner: the tracker comments and items, the pull request comments and the pull request opened.
func foreignWrites(run foreignWriteRun) []string {
	run.writer.mu.Lock()
	defer run.writer.mu.Unlock()

	writes := append([]string{}, run.writer.notes...)
	writes = append(writes, run.writer.created...)
	writes = append(writes, run.rig.h.forge.notes...)
	writes = append(writes, run.rig.h.forge.reviewed...)

	return append(writes, run.rig.h.forge.opened...)
}

// foreignHits counts the writes that hold the marker.
func foreignHits(writes []string, marker string) int {
	hits := 0

	for _, write := range writes {
		if strings.Contains(write, marker) {
			hits++
		}
	}

	return hits
}

// runForeignWrite runs the item of the scenario. A foreign item has a contributor as the author of its issue and runs in the sandbox on a host that passes the check.
func runForeignWrite(t *testing.T, test foreignWriteCase, foreign bool) foreignWriteRun {
	t.Helper()

	run, mode := prepareForeignWrite(t, test, foreign)
	engine := run.rig.h.engine(t)
	in, err := pinnedInput(engine.checker, testItem, testProject, run.file, mode)
	require.NoError(t, err)

	in.Entry = "pipeline"

	// A hold waits for the owner, so the scenarios of a hold note answer it with the first option of the note. No other scenario waits.
	if strings.Contains(test.name, "hold note") {
		answer := foreignAgentMarker + " one"
		if strings.HasSuffix(test.name, "domain audit") {
			answer = domainForAny
		}

		_, err = answerHoldsWhileRunning(t, run.rig.h, answer, func() (ItemResult, error) { return engine.run(in) })
	} else {
		_, err = engine.run(in)
	}

	require.NoError(t, err, "the run must end: a run that fails is a broken instrument, not a result")

	return run
}

// prepareForeignWrite builds the rig of the scenario with the markers in the item and in every agent answer, and returns it with the sandbox mode of the run.
func prepareForeignWrite(t *testing.T, test foreignWriteCase, foreign bool) (foreignWriteRun, RunOption) {
	t.Helper()

	run := test.build(t)
	rig := run.rig
	rig.h.items = &fakeItems{fields: map[string]string{"id": testItem, "title": "a title " + foreignItemMarker, "body": foreignItemMarker}}

	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		done := inner(request)
		done.Text = foreignAgentMarker + planPoints

		return done
	}

	mode := modeOff()

	if foreign {
		rig.h.preflight = &originReads{fakePreflight: &fakePreflight{}, answers: []originAnswer{originOf("issue", "CONTRIBUTOR")}}
		rig.h.hosts = failingHosts{}
		mode = RunSandbox(model.SandboxOn)
	}

	return run, mode
}

func TestExampleForeign_AForeignItemGetsNoAgentTextAndNoItemTextInAnyWriteUnderTheOwnersCredential(t *testing.T) {
	t.Parallel()

	for _, test := range foreignWriteCases() {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			writes := foreignWrites(runForeignWrite(t, test, true))

			require.NotEmpty(t, writes, "control: the scenario writes something under the owner's credential, so an empty list is not a pass")
			assert.Zero(t, foreignHits(writes, foreignAgentMarker), "no write holds the text of the agents: %q", writes)
			assert.Zero(t, foreignHits(writes, foreignItemMarker), "no write holds the title or the body of the foreign item: %q", writes)
			assert.Positive(t, foreignHits(writes, test.fixed), "the writer posts its fixed sentence: %q", writes)
		})
	}
}

func TestExampleForeign_AnOwnerItemKeepsTheAgentTextInItsWrites(t *testing.T) {
	t.Parallel()

	for _, test := range foreignWriteCases() {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			writes := foreignWrites(runForeignWrite(t, test, false))

			assert.Positive(t, foreignHits(writes, foreignAgentMarker), "the owner's own item keeps the text of the agents in its writes: %q", writes)
			assert.Zero(t, foreignHits(writes, test.fixed), "the owner's own item gets no fixed sentence of a foreign item: %q", writes)
		})
	}
}

func TestExampleForeign_AForeignItemOpensTheDraftWithItsIdAndTheOwnersItemWithTheWordsOfTheLane(t *testing.T) {
	t.Parallel()

	foreign := runForeignWrite(t, foreignWriteCases()[1], true)
	owner := runForeignWrite(t, foreignWriteCases()[1], false)

	assert.Equal(t, []string{"Work on o/r#" + testItem}, openedTitles(foreign), "a foreign item opens the draft with its id as the title")
	assert.Equal(t, []string{"a title"}, openedTitles(owner), "an owner item opens the draft with the title of the implement lane")
	assert.Zero(t, foreignHits(foreign.rig.h.forge.opened, foreignItemMarker), "no part of the draft of a foreign item is the text of the issue")
	assert.Zero(t, foreignHits(owner.rig.h.forge.opened, foreignItemMarker), "the draft of an owner item copies no text of the issue")
}

// openedTitles is the title of each pull request that the run opened. A record of the forge fake is project|item|title|body|base|parent.
func openedTitles(run foreignWriteRun) []string {
	titles := []string{}

	for _, opened := range run.rig.h.forge.opened {
		titles = append(titles, strings.Split(opened, "|")[2])
	}

	return titles
}

// writerBuiltins are the builtins that write to the tracker or the forge under the credential of the owner, and write, which changes a system outside the run.
// Each call of one is audited. The other builtins of the engine are sorted into the three lists below, so a new builtin needs a judgement.
var writerBuiltins = []string{
	"item_comment", "item_create", "item_status", "pr_comment", "pr_review", "pr_open", "pr_edit", "pr_thread_resolve", "pr_take", "issue_edit",
	"push", "push_tag", "merge", "hand_off", "round_sync", "round_land", "round_cut", "integration_pull", "ci_sweep", "write",
}

// fixedWriters are the builtins that write a value of the engine only, so their calls are not audited one by one.
var fixedWriters = map[string]string{
	"gate": "it posts the green status of the gate with a fixed description and a digest",
	"wait": "with holds it sets the status hold of the item",
}

// programRunners run a program of the workflow. docs/design/trust.md states that a forge write is no command step.
var programRunners = []string{"agent", "command"}

// nonWriters are the builtins that write nothing to the tracker or the forge. spawn and cancel post no text there: the child run takes and frees the claim of its item.
var nonWriters = []string{
	"base_fetch", "base_tip", "cancel", "closing_references", "earlier_calls", "earlier_reads", "env", "facts", "first_of", "forbidden_patterns", "gather", "host_teardown", "host_up",
	"issue_assignees", "issue_state", "item_list", "item_read", "item_stop", "keep_issues", "landing_proof", "lease_release", "lease_take", "next_pass", "now",
	"paths_outside", "patched", "pr_checks", "pr_closing", "pr_feedback", "pr_fetch", "pr_history", "pr_list", "pr_merged", "pr_read", "pr_state", "preflight",
	"progress", "publish", "recv", "remote_branch", "round_pass", "run_read", "sandbox", "send", "sleep", "spawn", "stream", "struct",
}

func TestExampleForeign_EveryBuiltinOfTheEngineIsSortedAsAWriterOrNot(t *testing.T) {
	t.Parallel()

	sorted := slices.Concat(writerBuiltins, slices.Collect(maps.Keys(fixedWriters)), programRunners, nonWriters)

	assert.ElementsMatch(t, moduleRegistry(t).Names(), sorted, "a new builtin belongs to writerBuiltins when it writes to the tracker or the forge, and else to one of the other lists, each name in one list")
}

// libraryFiles are the files of the library, and the files that the workflow of the remediation example loads from its own folder.
func libraryFiles(t *testing.T) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join("..", "workflow", "lib", "*.star"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	own, err := filepath.Glob(loopFile("*.star"))
	require.NoError(t, err)
	require.Contains(t, own, loopFile("review_fix.star"))

	return append(files, slices.DeleteFunc(own, func(path string) bool { return filepath.Base(path) == "workflow.star" })...)
}

// writerCalls are the writer builtins and each public function of the library that ends in a call of one, directly or through other functions.
func writerCalls(t *testing.T) []string {
	t.Helper()

	writers := slices.Clone(writerBuiltins)
	private := map[string][]string{}

	for grown := true; grown; {
		grown = false

		for _, path := range libraryFiles(t) {
			for _, name := range newWriterDefs(t, path, slices.Concat(writers, private[path])) {
				grown = true

				if strings.HasPrefix(name, "_") {
					private[path] = append(private[path], name)
				} else {
					writers = append(writers, name)
				}
			}
		}
	}

	return writers
}

// newWriterDefs are the functions of the file that are not in writers yet and that call one of them.
func newWriterDefs(t *testing.T, path string, writers []string) []string {
	t.Helper()

	file := parsedFlow(t, path)
	aliases := loadedWriters(file, writers)
	found := []string{}

	for _, stmt := range file.Stmts {
		if def, isDef := stmt.(*syntax.DefStmt); isDef && !slices.Contains(writers, def.Name.Name) && len(statementSites(def, writers, aliases)) > 0 {
			found = append(found, def.Name.Name)
		}
	}

	return found
}

// auditedWrite is one call of a writer in the example or in the library, with the reason that it is safe for a foreign item.
// The site is the function that holds the call, the writer, and the start of the name of the step.
type auditedWrite struct {
	site string
	why  string
}

// auditedWriteSites lists every call of a writer in the example file. A call that is not here has not been judged: the author of the call decides whether its text can hold
// agent text, and either adds a scenario to foreignWriteCases or states the reason that the text is the engine's own.
func auditedWriteSites() []auditedWrite {
	return []auditedWrite{
		{"sweep_runs.ci_sweep()", "no text: it cancels and reruns Actions runs"},
		{"hand_to_owner.hand_off()", "no text: the guards of merge mark the pull request ready"},
		{"file_parked.item_create(file-)", "scenario: an uncaused red, and the parked findings of the settle step"},
		{"file_older.item_create(older-)", "scenario: an older fault. A foreign item files none"},
		{"file_older.pr_comment(older-faults)", "scenario: an older fault. A foreign item gets the fixed sentence with the count"},
		{"parent_closed_stop.item_comment(parent-closed)", "no agent text: the reason that names the parent and the merged pull request"},
		{"parent_closed_stop.item_status(hold-parent)", "no text: a status of the item"},
		{"land.item_comment(stop-)", "no agent text: the reason of the engine for a skipped item"},
		{"land.item_status(stop-hold-)", "no text: a status of the item"},
		{"land.item_comment(scope-no-)", "no agent text: the reason of the scope check"},
		{"land.item_status(scope-hold-)", "no text: a status of the item"},
		{"land.batch_merge(round-gate-%d)", "no text: the call has land False, so it gates the union and merges nothing"},
		{"land.batch_merge(round-land-%d)", "no agent text: a merge posts no comment, a red member gets the failed status of the gate only, and the draft of a foreign item has a fixed title and body"},
		{"land.item_comment(no-)", "no agent text: the reason of the merge check"},
		{"land.item_status(hold-)", "no text: a status of the item"},
		{"report_survival.pr_comment(round-survival-%d)", "no agent text: commit ids, the numbers of the pull requests of the members, counts and the name of the round branch"},
		{"review_foreign.pr_review(take-review-post)", "no agent text: the fixed sentence with the count of the findings (TestForeignRoute_AForeignPullRequestGetsOneReviewAtItsHead)"},
		{"take_over.pr_take(take-notice)", "no agent text: the fixed notice of the engine with its hours"},
		{"take_over.pr_take(take-claim)", "no agent text: the take of the engine"},
		{"answer_threads.resolve_answered(threads)", "no text: it resolves the threads that the owner named by id"},
		{"foreign_followup.item_create(foreign-followup)", "no agent text: a count"},
		{"record_merge.item_comment(merged-)", "no agent text: the base and the head"},
		{"record_merge.item_status(closed-)", "no text: a status of the item"},
		{"record_merge.item_comment(part-)", "no agent text: the fixed sentence that a part of the item is fixed"},
		{"set_closing_line.pr_edit(closing-line)", "no agent text: the closing line of the run in the body that the run wrote last, and a foreign item has no words of a lane there"},
		{"set_closing_line.pr_edit(closing-line-kept)", "no agent text: the body that the forge holds with the closing line changed, checked by forbid_text"},
		{"sync_check.round_sync()", "no agent text: a fixed title and body with the names of the trunk and the round branch, and a fixed comment on each sync pull request that it replaces"},
		{"sync_land.round_land(sync-land-%d)", "no agent text: it merges the sync pull request and posts the gate and review statuses with fixed text"},
		{"sync_trunk.push(push-sync-%d)", "a round item has no author and is never foreign: the agent's merge commit of the trunk into the round branch"},
		{"round_integration.integration_pull()", "no agent text of a foreign item: the numbers and titles of the pull requests merged into the round branch, and the draft of a foreign item has a fixed title"},
		{"next_round.round_cut(round-cut)", "no text: it makes a branch and moves the base of pull requests"},
		{"record_base_reds.write(base-reds)", "no agent text: the reds of the project file, the time and the tip, and a foreign run refuses a write"},
		{"_hand_row.pr_review(handed-note-%s-%d)", "no agent text: the names of two streams of the project file and the approved head"},
		{"_hand_row.tag_pull(handed-label-%s-%d)", "no agent text: the labels of two streams of the project file"},
		{"_lane.handoff_agent(implement)", "no agent text: the hold at the context cap writes a fixed note with the name of the step"},
		{"_lane.handoff_agent(implement-sweep)", "no agent text: the hold at the context cap writes a fixed note with the name of the step"},
		{"_lane.hold_item(hold-implement-%d)", "scenario: a hold note of the implement lane"},
		{"_lane.hold_item(hold-plan-%d)", "scenario: a hold note of the plan"},
		{"_lane.item_status(hold-domain)", "no text: a status of the item"},
		{"ask_domain.item_comment(domain-note)", "scenario: a hold note of the domain audit"},
		{"ask_domain.item_status(domain-open)", "no text: a status of the item"},
		{"_lane.push(push-implement)", "the commit messages of the agent reach the branch, also for a foreign item: docs/design/trust.md states that the push of the lane is not covered"},
		{"_lane.pr_open(draft)", "scenario: every foreign run opens the draft"},
		{"write_words.pr_edit(draft-text-%d)", "a foreign item has no words of a lane: draft_text of _lane is False for it, and a test asserts that no edit is asked"},
		{"_reviewed.handoff_agent()", "no agent text: the hold at the context cap writes a fixed note with the name of the step"},
		{"_reviewed.review_fix()", "its writes are the pushes of the fix lane: docs/design/trust.md states that the push of the lane is not covered"},
		{"_reviewed.hold_item(hold-fix-%d)", "scenario: a hold note of a fix lane"},
		{"_reviewed.item_comment(parked-)", "scenario: an uncaused red"},
		{"_reviewed.item_comment(rejected)", "scenario: a rejected review"},
		{"_reviewed.item_status(hold-rejected)", "no text: a status of the item"},
		{"_reviewed.item_comment(regression-rise)", "no agent text: counts of the regression rise"},
		{"_reviewed.item_status(hold-regression-rise)", "no text: a status of the item"},
		{"_reviewed.item_comment(design)", "scenario: a design decision"},
		{"_reviewed.item_status(hold-design)", "no text: a status of the item"},
		{"_reviewed.push(push-settle)", "the commit messages of the settle agent reach the branch, also for a foreign item: docs/design/trust.md states that the push of the lane is not covered"},
		{"claim_left.hold_item(claim-unread)", "no agent text: a fixed question with the numbers of the comments"},
		{"claim_left.item_status(hold-unread)", "no text: a status of the item"},
		{"hold_claimed.item_comment(claimed)", "scenario: a foreign item gets a fixed sentence and no agent text (TestExampleClaimComment_AForeignItemGetsAFixedSentenceAndNoTextOfTheAgent)"},
		{"hold_claimed.item_status(hold-claimed)", "no text: a status of the item"},
		{"_reviewed.pr_comment(approved)", "scenario: an approval with the plan, and with wontfix findings"},
		{"_reviewed.pr_review(approved-review)", "scenario: a foreign approval posts the fixed sentence only, and an owner item posts no review"},
	}
}

// auditedLibrarySites lists every call of a writer in the files of the library, by the same rule.
func auditedLibrarySites() []auditedWrite {
	return []auditedWrite{
		{"_merge.merge()", "no text of its own: it merges the union or posts the failed status of a red member, and posts no comment"},
		{"_held.hold_item()", "no agent text: a fixed note with the name of the step and the count of the hand-offs"},
		{"hold_item.item_comment()", "the note for the owner: the scenarios of the hold notes run it"},
		{"hold_item.item_status()", "no text: a status of the item"},
		{"hold_unmoved.hold_item()", "no agent text: the comment is a fixed sentence, and the question with the report of the agent stays in the run"},
		{"hold_unmoved.item_status()", "no text: the status hold after the answer that stops the run"},
		{"hold_unmoved.item_status()", "no text: the status open after the answer for the agent"},
		{"_ask_about.hold_unmoved()", "no agent text: hold_unmoved writes a fixed comment"},
		{"edit_pull.pr_edit()", "the title and the body of the pull request of the item: the forge refuses a pull request of another author, and forbid_text refuses a text with a pattern. The example does not call it"},
		{"tag_pull.issue_edit()", "labels and a milestone that the repository has already: no text reaches the forge as text, and forbid_text refuses a pattern"},
		{"_scoped_fix.push(push-fix-%d)", "the commit messages of the fix agent reach the branch: docs/design/trust.md states that the push of the lane is not covered"},
		{"resolve_answered.pr_thread_resolve()", "no text: it resolves a thread"},
	}
}

// writeSites reads a Starlark file and lists each call of a writer as `function.writer(name)`, with the start of the literal name of the step. A name that a load binds to a writer counts as that writer. A writer that the file
// names in any other place than a call (an alias, a list, a return value) is listed as `function.alias writer`, because the count of calls then misses its calls.
func writeSites(t *testing.T, path string) []string {
	t.Helper()

	parsed := parsedFlow(t, path)
	writers := writerCalls(t)
	sites := []string{}
	aliases := loadedWriters(parsed, writers)

	for _, stmt := range parsed.Stmts {
		if _, isLoad := stmt.(*syntax.LoadStmt); !isLoad {
			sites = append(sites, statementSites(stmt, writers, aliases)...)
		}
	}

	return sites
}

// parsedFlow is the syntax of a Starlark file, with each name resolved to its binding.
func parsedFlow(t *testing.T, path string) *syntax.File {
	t.Helper()

	text, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)

	parsed, err := model.StarlarkFileOptions().Parse(path, text, 0)
	require.NoError(t, err)
	require.NoError(t, resolve.File(parsed, func(string) bool { return true }, starlark.Universe.Has))

	return parsed
}

// loadedWriters maps each local name that a top-level load binds to a writer onto the name of that writer in its module. A load of a name that is no writer binds nothing here.
func loadedWriters(file *syntax.File, writers []string) map[string]string {
	aliases := map[string]string{}

	for _, stmt := range file.Stmts {
		load, isLoad := stmt.(*syntax.LoadStmt)
		if !isLoad {
			continue
		}

		for i, from := range load.From {
			if slices.Contains(writers, from.Name) {
				aliases[load.To[i].Name] = from.Name
			}
		}
	}

	return aliases
}

// writerNamed is the writer that a name stands for in the file: a load alias of a writer, or the name of a writer.
func writerNamed(ident *syntax.Ident, stmt syntax.Stmt, writers []string, aliases map[string]string) (string, bool) {
	if isOwnName(ident, stmt) {
		return "", false
	}

	name := ident.Name
	if writer, isAlias := aliases[name]; isAlias {
		return writer, true
	}

	return name, slices.Contains(writers, name)
}

// statementSites lists the writers of one top-level statement, with the load aliases of the file counted as their writers. The name of a function is no use of its own writer, so the def of hold_item lists nothing for its name.
func statementSites(stmt syntax.Stmt, writers []string, aliases map[string]string) []string {
	owner, skip := "top level", (*syntax.Ident)(nil)
	if def, isDef := stmt.(*syntax.DefStmt); isDef {
		owner, skip = def.Name.Name, def.Name
	}

	sites := []string{}
	called := map[*syntax.Ident]bool{}

	syntax.Walk(stmt, func(node syntax.Node) bool {
		call, isCall := node.(*syntax.CallExpr)
		if !isCall {
			return true
		}

		if fn, isName := call.Fn.(*syntax.Ident); isName {
			if writer, isWriter := writerNamed(fn, stmt, writers, aliases); isWriter {
				called[fn] = true
				sites = append(sites, owner+"."+writer+"("+stepNameOf(call)+")")
			}
		}

		return true
	})

	syntax.Walk(stmt, func(node syntax.Node) bool {
		if name, isName := node.(*syntax.Ident); isName && name != skip && !called[name] {
			if writer, isWriter := writerNamed(name, stmt, writers, aliases); isWriter {
				sites = append(sites, owner+".alias "+writer)
			}
		}

		return true
	})

	return sites
}

// isOwnName reports a name that cannot stand for a writer: the key of a keyword argument or the name of a field, which has no binding, and a variable that the statement binds itself.
// A name that a load binds is bound outside the statement, so it still counts.
func isOwnName(name *syntax.Ident, stmt syntax.Stmt) bool {
	binding, bound := name.Binding.(*resolve.Binding)
	if !bound {
		return true
	}

	if binding.Scope != resolve.Local && binding.Scope != resolve.Cell && binding.Scope != resolve.Free {
		return false
	}

	start, end := stmt.Span()

	return binding.First.NamePos.Line >= start.Line && binding.First.NamePos.Line <= end.Line
}

// stepNameOf is the literal start of the argument name of a call: `"stop-" + id` gives `stop-`, and a name with no literal start gives the empty text.
func stepNameOf(call *syntax.CallExpr) string {
	for _, arg := range call.Args {
		if pair, isPair := arg.(*syntax.BinaryExpr); isPair && pair.Op == syntax.EQ {
			if key, isKey := pair.X.(*syntax.Ident); isKey && key.Name == "name" {
				return literalStart(pair.Y)
			}
		}
	}

	return ""
}

// literalStart is the text of a string literal, or the literal start of a sum or a format of one.
func literalStart(expr syntax.Expr) string {
	switch node := expr.(type) {
	case *syntax.Literal:
		if text, isText := node.Value.(string); isText {
			return text
		}

		return ""
	case *syntax.BinaryExpr:
		return literalStart(node.X)
	default:
		return ""
	}
}

func TestExampleForeign_EveryWriteCallOfTheExampleIsOneThatWasAudited(t *testing.T) {
	t.Parallel()

	_, example := exampleRig(t, func(int) string { return "approve" })

	want := []string{}
	for _, audited := range slices.Concat(auditedWriteSites(), auditedLibrarySites()) {
		assert.NotEmpty(t, audited.why, "%s needs the reason that it is safe", audited.site)
		want = append(want, audited.site)
	}

	got := writeSites(t, example)
	for _, path := range libraryFiles(t) {
		got = append(got, writeSites(t, path)...)
	}

	assert.ElementsMatch(t, want, got, "a call of a writer that is not in auditedWriteSites has not been judged for a foreign item, and a writer that the file names with no call hides its calls")
}

func TestExampleForeign_ANameOfAWriterThatIsNoCallIsListedAsAnAlias(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "def main(item):\n    say = item_comment\n    say(name = \"x\", id = item.id, key = \"k\", text = \"t\")\n    item_comment(name = \"y\" + item.id, id = item.id, key = \"k\", text = \"t\")\n")

	assert.ElementsMatch(t, []string{"main.alias item_comment", "main.item_comment(y)"}, writeSites(t, file), "the alias is listed, and a call is listed with the start of its name")
}

// loadAliasForms are the two forms of the name of a step that the audit lists.
var loadAliasForms = map[string]string{
	"literal_name": `"x"`,
	"sum_name":     `"x-" + item.id`,
}

func TestExampleForeign_ACallThroughALoadAliasListsTheSitesOfTheDirectCall(t *testing.T) {
	t.Parallel()

	for _, writer := range writerCalls(t) {
		for formName, form := range loadAliasForms {
			t.Run(writer+"/"+formName, func(t *testing.T) {
				t.Parallel()

				direct := "def main(item):\n    " + writer + "(name = " + form + ", id = item.id, text = \"t\")\n"
				aliased := "load(\"@beehest//w.star\", second = \"" + writer + "\")\ndef main(item):\n    second(name = " + form + ", id = item.id, text = \"t\")\n"

				want := writeSites(t, writeFlow(t, direct))
				require.NotEmpty(t, want, "the direct call lists a site")
				assert.ElementsMatch(t, want, writeSites(t, writeFlow(t, aliased)), "the name that a load binds to a writer counts as the writer")
			})
		}
	}
}

func TestExampleForeign_AnEqualsAliasOfALoadAliasIsListedAsAnAliasOfTheWriter(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "load(\"@beehest//w.star\", hold = \"hold_item\")\ndef main(item):\n    say = hold\n    say(name = \"x\", id = item.id, text = \"t\")\n")

	assert.Equal(t, []string{"main.alias hold_item"}, writeSites(t, file))
}

func TestExampleForeign_ALoadAliasInAListIsListedAsAnAliasOfTheWriter(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "load(\"@beehest//w.star\", hold = \"hold_item\")\ndef main(item):\n    for w in [hold]:\n        w(name = \"x\", id = item.id, text = \"t\")\n")

	assert.Equal(t, []string{"main.alias hold_item"}, writeSites(t, file))
}

func TestExampleForeign_AVariableAKeywordAndAFieldSpelledAsAWriterListNothing(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "def main(item, push):\n    merge = push\n    struct(write = merge)\n    item.hand_off(merge)\n")

	assert.Empty(t, writeSites(t, file), "none of the names is the builtin")
}

func TestExampleForeign_ALoadAliasCallAddedToTheExampleAddsOneSite(t *testing.T) {
	t.Parallel()

	_, example := exampleRig(t, func(int) string { return "approve" })
	text, err := os.ReadFile(filepath.Clean(example))
	require.NoError(t, err)

	added := string(text) + "\nload(\"@beehest//hold.star\", second = \"hold_item\")\n\ndef _mutation(item):\n    second(name = \"m-\" + item.id, id = item.id, text = \"t\")\n"

	got := writeSites(t, writeFlow(t, added))

	assert.Len(t, got, len(writeSites(t, example))+1, "the call through the alias is one new site")
	assert.Contains(t, got, "_mutation.hold_item(m-)")
}

func TestExampleForeign_ALoadOfAWriterByItsOwnNameListsOneCall(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "load(\"@beehest//w.star\", \"hold_item\")\ndef main(item):\n    hold_item(name = \"x\", id = item.id, text = \"t\")\n")

	assert.Equal(t, []string{"main.hold_item(x)"}, writeSites(t, file))
}

func TestExampleForeign_ALoadAliasSpelledAsAnotherWriterIsListedAsTheWriterItBinds(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "load(\"@beehest//w.star\", item_comment = \"hold_item\")\ndef main(item):\n    item_comment(name = \"x\", id = item.id, text = \"t\")\n")

	assert.Equal(t, []string{"main.hold_item(x)"}, writeSites(t, file), "the name binds hold_item, so the call is a call of hold_item and not of the builtin item_comment")
}

func TestExampleForeign_OneLoadThatBindsSeveralNamesListsTheCallOfEachWriter(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "load(\"@beehest//w.star\", other = \"claim_stop\", second = \"hold_item\", third = \"pr_open\")\ndef main(item):\n    other(name = \"o\")\n    second(name = \"s\", id = item.id, text = \"t\")\n    third(name = \"t\", id = item.id, text = \"t\")\n")

	assert.ElementsMatch(t, []string{"main.hold_item(s)", "main.pr_open(t)"}, writeSites(t, file), "each name of the load maps to its own writer, and a non-writer in the first place binds nothing")
}

func TestExampleForeign_ALoadAliasThatNoCodeUsesListsNothing(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "load(\"@beehest//w.star\", hold = \"hold_item\")\ndef main(item):\n    pass\n")

	assert.Empty(t, writeSites(t, file))
}

func TestExampleForeign_ALoadAliasOfANameThatIsNoWriterListsNothing(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "load(\"@beehest//w.star\", other = \"claim_stop\")\ndef main(item):\n    other(name = \"x\")\n")

	assert.Empty(t, writeSites(t, file))
}

func TestExampleForeign_ALoadOfANonWriterUnderTheNameOfAWriterStillListsTheBuiltin(t *testing.T) {
	t.Parallel()

	file := writeFlow(t, "load(\"@beehest//w.star\", item_comment = \"other\")\ndef main(item):\n    item_comment(name = \"x\", id = item.id, key = \"k\", text = \"t\")\n")

	assert.Equal(t, []string{"main.item_comment(x)"}, writeSites(t, file))
}

// resumedForeignExample starts the approval scenario of a foreign item in the example and stops the engine while the plan agent holds, which is after the lane judged the item.
// With `before` set, the example file of that first start is the file before the judgement existed (the patched call false). The run then moves onto the file as it is, answers the plan agent,
// and ends. The forge reads the author as `after` from the resume on. It returns the finished run and the names of its steps.
func resumedForeignExample(t *testing.T, before bool, after string) (foreignWriteRun, []string) {
	t.Helper()

	run, mode := prepareForeignWrite(t, foreignWriteCases()[1], true)
	h := run.rig.h

	current, err := os.ReadFile(filepath.Clean(run.file))
	require.NoError(t, err)

	if before {
		old := strings.Replace(string(current), `if patched("foreign-judgement"):`, "if False:", 1)
		require.NotEqual(t, string(current), old, "the example holds the patched judgement")
		require.NoError(t, os.WriteFile(run.file, []byte(old), 0o600)) //nolint:gosec // the example copy of this test
	}

	h.agents.hangAt = 1 // the plan agent is the first agent of the lane, and it holds, so the run is open after the judgement

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	in, err := pinnedInput(first.checker, testItem, testProject, run.file, mode)
	require.NoError(t, err)

	in.Entry = "pipeline"

	go func() { _, _ = first.run(in) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= 1 }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(h)

	require.NoError(t, os.WriteFile(run.file, current, 0o600)) //nolint:gosec // the example copy of this test

	origin, isOrigin := h.preflight.(*originReads)
	require.True(t, isOrigin)
	origin.mu.Lock()
	origin.answers = []originAnswer{originOf("issue", after)}
	origin.mu.Unlock()

	h.agents.hangAt = 0
	require.NoError(t, h.client(t, testVersion).ResumeOnThisFile(testItem))

	engine := h.engine(t)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		last, found, readErr := latestRun(engine.store(), testItem)

		return readErr == nil && found && last.terminal()
	}))

	last, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, runDone, stateOf(last.Status.Status), "the run ends done: %v", last.Status.Error)

	return run, stepNamesOf(t, engine, testRun)
}

func TestExampleForeign_AResumedRunOfTheExampleKeepsTheJudgementOfItsFirstStart(t *testing.T) {
	t.Parallel()

	run, names := resumedForeignExample(t, false, "OWNER")
	writes := foreignWrites(run)

	assert.Equal(t, 1, countPrefixed(names, "item_read:origin#"), "the run read the judgement once, and the resume replays it: %v", names)
	assert.Positive(t, foreignHits(writes, "The plan is in the run record, not here"), "the approval of the resumed run is the fixed sentence, though the author reads as the owner now: %q", writes)
	assert.Zero(t, foreignHits(writes, foreignAgentMarker), "no write of the resumed run holds the text of the agents: %q", writes)
}

func TestExampleForeign_AnOpenRunThatPassedTheJudgementPointOfTheOldFileReplaysAndWritesNoAgentText(t *testing.T) {
	t.Parallel()

	run, names := resumedForeignExample(t, true, "CONTRIBUTOR")
	writes := foreignWrites(run)

	assert.Zero(t, countPrefixed(names, "item_read:origin#"), "a run that passed the point records no read of the judgement: %v", names)
	assert.Zero(t, countPrefixed(names, "DBOS.patch-foreign-judgement"), "a run that passed the call records no marker: %v", names)
	assert.Positive(t, foreignHits(writes, "The plan is in the run record, not here"), "a run with no recorded judgement counts as foreign: %q", writes)
	assert.Zero(t, foreignHits(writes, foreignAgentMarker), "no write of the replayed run holds the text of the agents: %q", writes)
}

// countPrefixed counts the step names that start with the prefix.
func countPrefixed(names []string, prefix string) int {
	count := 0

	for _, name := range names {
		if strings.HasPrefix(name, prefix) {
			count++
		}
	}

	return count
}

// holdNotesOf is the writes of the run that are the comment of a hold. The run goes on after the answer, so it also writes the comments of its later steps.
func holdNotesOf(writes []string) []string {
	notes := []string{}

	for _, write := range writes {
		if strings.Contains(write, "-hold-note-") {
			notes = append(notes, write)
		}
	}

	return notes
}

func TestExampleForeign_AForeignRunThatEndsWithNoPullRequestGetsASentenceWithItsIdAndNoLink(t *testing.T) {
	t.Parallel()

	implement := foreignWrites(runForeignWrite(t, foreignWriteCases()[3], true))
	fix := foreignWrites(runForeignWrite(t, foreignWriteCases()[4], true))

	assert.Positive(t, foreignHits(implement, "not here. Item "+testItem+"."), "the hold of the implement lane names the item: %q", implement)
	assert.Zero(t, foreignHits(holdNotesOf(implement), "pull request"), "no pull request exists when the implement lane holds, so the sentence of the hold has no link to one: %q", implement)
	assert.Positive(t, foreignHits(holdNotesOf(fix), "pull request o/r#"), "the hold of a fix lane names the pull request: %q", fix)
}

func TestExampleForeign_AForeignItemWithNoFindingLeftOpenGetsNoCountComment(t *testing.T) {
	t.Parallel()

	writes := foreignWrites(runForeignWrite(t, foreignWriteCases()[1], true))

	require.NotEmpty(t, writes, "control: the run writes its approval, so an empty list is not a pass")
	assert.Zero(t, foreignHits(writes, "The review loop left"), "a review that leaves no finding open writes no count of findings: %q", writes)
}

// settledForeignOrOwner runs the example to the ruling of the owner, who parks every finding, and makes the settle agent write the parked finding with the marker as its title.
func settledForeignOrOwner(t *testing.T, foreign bool) *fakeWriter {
	t.Helper()

	rig, file := exampleRig(t, func(int) string { return "changes" })
	rig.setRound("fix_rounds", oneFixRound)
	writer := newFakeWriter()
	rig.h.writer = writer

	plain := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		done := plain(request)

		if strings.Contains(request.Prompt, settleMarker) {
			rig.putOutputs(request.OutputFile, map[string]string{"parked": strings.ReplaceAll(parkedOne, "The retry loop never stops", foreignAgentMarker), "pr_title": "a title", "pr_text": "a body"})
		}

		return done
	}

	mode := modeOff()

	if foreign {
		rig.h.preflight = &originReads{fakePreflight: &fakePreflight{}, answers: []originAnswer{originOf("issue", "CONTRIBUTOR")}}
		rig.h.hosts = failingHosts{}
		mode = RunSandbox(model.SandboxOn)
	}

	engine := rig.h.engine(t)
	in, err := pinnedInput(engine.checker, testItem, testProject, file, mode)
	require.NoError(t, err)

	in.Entry = "pipeline"
	done := make(chan runOutcome, 1)

	go func() {
		result, runErr := engine.run(in)
		done <- runOutcome{result: result, err: runErr}
	}()

	waitOn(t, ownerAsks(t, rig.h))
	require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))
	require.NoError(t, receive(t, done).err)

	return writer
}

func TestExampleForeign_AFindingThatTheOwnerParkedFilesNoIssueForAForeignItem(t *testing.T) {
	t.Parallel()

	foreign := settledForeignOrOwner(t, true)

	assert.Empty(t, foreign.created, "a foreign item files no issue for a parked finding")
	assert.Zero(t, foreignHits(foreign.notes, foreignAgentMarker), "no comment holds the text of the settle agent: %q", foreign.notes)
	assert.Positive(t, foreignHits(foreign.notes, "The review loop left 1 findings open"), "the item gets the count and the link: %q", foreign.notes)
}

func TestExampleForeign_AFindingThatTheOwnerParkedStillFilesItsIssueForAnOwnerItem(t *testing.T) {
	t.Parallel()

	owner := settledForeignOrOwner(t, false)

	assert.Len(t, owner.created, 1, "an owner item files its parked finding")
	assert.Positive(t, foreignHits(owner.created, foreignAgentMarker), "the issue of an owner item holds the title of the finding")
}

func TestExampleTake_TheForeignReviewIsPostedAtItsHead(t *testing.T) {
	t.Parallel()

	foreign := runForeignWrite(t, foreignWriteCases()[1], true)
	owner := runForeignWrite(t, foreignWriteCases()[1], false)

	head := foreign.rig.head
	sentence := "The review approved the head " + head + ". The plan is in the run record, not here. The review accepted 0 findings as wontfix. Item " + testItem + ", pull request o/r#" + strconv.Itoa(testPull) + "."

	require.Len(t, foreign.rig.h.forge.reviewed, 1, "a foreign item posts one review")
	assert.Equal(t, testProject+"|"+testItem+"#pr"+strconv.Itoa(testPull)+"|"+testRun+":approved-review|"+head+"|comment|"+sentence, foreign.rig.h.forge.reviewed[0], "the review is attached to the head that the gate ran on, with the fixed sentence")
	assert.Empty(t, owner.rig.h.forge.reviewed, "an owner item posts no review")
}

func TestExampleTake_AForeignReviewPostsNoAgentText(t *testing.T) {
	t.Parallel()

	var approved []string

	for i, test := range foreignWriteCases()[:3] {
		reviews := runForeignWrite(t, test, true).rig.h.forge.reviewed

		assert.Zero(t, foreignHits(reviews, foreignAgentMarker), "%s: no review holds the text of the agents: %q", test.name, reviews)
		assert.Zero(t, foreignHits(reviews, foreignItemMarker), "%s: no review holds the text of the foreign item: %q", test.name, reviews)

		if i == 1 {
			approved = reviews
		}
	}

	assert.Positive(t, foreignHits(approved, "The plan is in the run record, not here"), "control: the approval posts its review, so an empty list is no pass")
}
