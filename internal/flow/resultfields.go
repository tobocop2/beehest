package flow

import (
	"encoding/json"
	"maps"
	"strings"

	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/ciruns"
	gatepkg "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// commitField is the result field of base_tip that holds the tip commit.
const commitField = "commit"

// unprovenField is the result field of landing_proof: each landed member that the forge cannot show on the base, with the reason.
const unprovenField = "unproven"

// refusedField is the result field of base_tip: each member of the batch whose code the run may not hold, with the reason.
const refusedField = "refused"

// The outputs of each builtin that records a step, one function each. The fields of a function are the fields in workflow.ResultFields,
// and a test compares them, so the check of a workflow file and the run read the same names.

// commandOutputs records the fields of a command: what the program printed, its exit code, the number of tries, and no error.
func commandOutputs(out CommandOutput, attempts int) map[string]any {
	fields := programOutputs(out, attempts)
	fields[errorField] = ""

	return fields
}

// programOutputs records what a program printed, its exit code and the number of tries.
func programOutputs(out CommandOutput, attempts int) map[string]any {
	return map[string]any{"stdout": out.Stdout, "stderr": out.Stderr, "rc": out.RC, attemptsField: attempts}
}

// attemptsField is the result field that counts the tries of a call.
const attemptsField = "attempts"

// writeOutputs records the fields of a write: what the program printed, its exit code and tries, the key of the call, and whether the read-back found the write done.
func writeOutputs(run CommandOutput, attempts int, key string, skipped bool) map[string]any {
	out := programOutputs(run, attempts)
	out["key"], out["skipped"] = key, skipped

	return out
}

// gateOutputs records the fields of a GateResult. A gate with no step records an empty list, never a null.
// required holds the names that the gate list of the project had when the gate ran. A merge reads them from this record, never from the config of the day.
// host_loss is an empty dict and host_losses is 0 here. Only a gate whose host job was lost and proved unable to run fills them: host_losses then counts
// the host losses of the item tree, this one included (recordLoss). step is empty here: the gate call that records the result fills it with its own step name (recordGate).
// gateKeyField is the field of a recorded gate that holds the digest of its gate key. The result that a workflow reads leaves it out.
const gateKeyField = "gate_key"

// The test counts of the steps go to a field of their own, which the workflow does not see.
func gateOutputs(passed bool, head, tree, report string, steps []GateStep, required []string) map[string]any {
	plain, counts := splitCounts(steps)
	outputs := map[string]any{
		"passed": passed, "head": head, treeName: tree, "report": report, "steps": plain, "required": append([]string{}, required...),
		hostLossKey: map[string]any{}, hostLossesKey: 0, stepField: "", failureField: "",
	}

	if len(counts) > 0 {
		outputs[gateTestsField] = counts
	}

	return outputs
}

// failureField is the field of a gate result that says what failed. It is empty for a gate that passed.
const failureField = "failure"

// failureTailLimit is the most bytes of the output of a failed gate that its failure holds, so the text fits a comment and a line of status.
const failureTailLimit = 1000

// gateFailure is the text of a failed gate for a person: the commit, the command, the failed steps and the end of what the commands printed.
func gateFailure(head, command string, steps []GateStep, printed string) string {
	var lines []string

	if head != "" {
		lines = append(lines, "Commit: "+head)
	}

	lines = append(lines, "Command: "+command)

	if failed := failedSteps(steps); len(failed) > 0 {
		lines = append(lines, "Failed steps: "+strings.Join(failed, ", "))
	}

	if end := failureTail(printed); end != "" {
		lines = append(lines, "The end of its output:", end)
	}

	return strings.Join(lines, "\n")
}

// failureTail is the end of the printed text, cut to failureTailLimit with the note of a cut.
func failureTail(printed string) string {
	end := strings.TrimSpace(printed)
	if len(end) > failureTailLimit {
		return model.KeptNote(failureTailLimit) + model.KeptEnd(end, failureTailLimit)
	}

	return end
}

// failedSteps are the names of the failed steps. The step of the gate command itself is left out, because the failure names the command.
func failedSteps(steps []GateStep) []string {
	var failed []string

	for _, step := range steps {
		if step.Status == failStatus && step.Name != gatepkg.StepCommand {
			failed = append(failed, step.Name)
		}
	}

	return failed
}

// splitCounts returns a copy of the steps with no test counts, and the counts by step name.
func splitCounts(steps []GateStep) ([]GateStep, map[string]*gatepkg.TestCount) {
	plain, counts := append([]GateStep{}, steps...), map[string]*gatepkg.TestCount{}

	for i := range plain {
		if plain[i].Tests != nil {
			counts[plain[i].Name], plain[i].Tests = plain[i].Tests, nil
		}
	}

	return plain, counts
}

// gateHostField, gateLogField and gateTestsField are the fields of a recorded gate that name its build host, the log of its job there and the test counts of its steps.
// The result that a workflow reads leaves them out: they are for the person who reads the status.
const (
	gateHostField  = "build_host"
	gateLogField   = "log"
	gateTestsField = "step_tests"
)

func teardownOutputs(down bool, reason string) map[string]any {
	return map[string]any{"down": down, reasonKey: reason}
}

func upOutputs(started bool, host string) map[string]any {
	return map[string]any{"started": started, hostKeyword: host}
}

// deferredOutputs records a host_up that started nothing because the host has a size table and the first gate starts it. Only this record holds the field deferred.
func deferredOutputs(host string) map[string]any {
	return map[string]any{"started": false, hostKeyword: host, "deferred": true}
}

// answerOutputs records the answer of a wait. timed_out is true when the deadline of the wait passed first, and the answer is then empty.
// answers holds the text of each person who answered, by name. It is an empty dict for a wait that names no people, never a null.
// verified holds, for each name that the engine read from the forge, the login, the comment and the item. It is an empty dict for an answer from the inbox.
func answerOutputs(answer string, answers map[string]string, verified map[string]forgeProof, timedOut bool) map[string]any {
	if answers == nil {
		answers = map[string]string{}
	}

	if verified == nil {
		verified = map[string]forgeProof{}
	}

	return map[string]any{"answer": answer, "answers": answers, "verified": verified, "timed_out": timedOut}
}

// createOutputs are the fields of item_create: the id of the item, whether this call filed it, and the cause of a write that failed with failure "return".
func createOutputs(id string, created bool, failure string) map[string]any {
	return map[string]any{"id": id, "created": created, errorField: failure}
}

// createZeros are the fields that the result of item_create gained after the first records: no write failed.
func createZeros() map[string]any { return map[string]any{errorField: ""} }

func statusOutputs(id, status string) map[string]any {
	return map[string]any{"id": id, statusKeyword: status}
}

func commentOutputs(id string) map[string]any { return map[string]any{"id": id} }

// prCommentOutputs are the fields of pr_comment: the number of the pull request, and the cause of a post that failed with failure "return".
func prCommentOutputs(number int, failure string) map[string]any {
	return map[string]any{numberField: number, errorField: failure}
}

// integrationOutputs are the fields of integration_pull: the number and the state of the integration pull request, and the cause of a call that failed with failure "return".
func integrationOutputs(number int, state, failure string) map[string]any {
	return map[string]any{numberField: number, stateField: state, errorField: failure}
}

// prReviewOutputs are the fields of pr_review: the number of the pull request that was reviewed, and the cause of a post that failed with failure "return".
func prReviewOutputs(number int, failure string) map[string]any {
	return map[string]any{numberField: number, errorField: failure}
}

// prEditOutputs are the fields of pr_edit: the number of the pull request, whether this call wrote a part, the text of the title and of the body after the call,
// the text that this call replaced, and the cause of an edit that failed with failure "return". A part that the call left alone has empty text.
func prEditOutputs(r EditResult, failure string) map[string]any {
	return map[string]any{numberField: r.Number, changedField: r.Changed, titleKeyword: r.Title, bodyKeyword: r.Body, "old_title": r.OldTitle, "old_body": r.OldBody, errorField: failure}
}

// issueEditOutputs are the fields of issue_edit: the number that it changed, whether this call wrote a part, the labels and the milestone after the call,
// the labels that this call put on and took off, the milestone that it replaced, and the cause of an edit that failed with failure "return". A list with nothing in it is empty, never missing.
func issueEditOutputs(r TagResult, failure string) map[string]any {
	return map[string]any{
		numberField: r.Number, changedField: r.Changed, "labels": listOrEmpty(r.Labels), "milestone": r.Milestone,
		"added": listOrEmpty(r.Added), "removed": listOrEmpty(r.Removed), "old_milestone": r.OldMilestone, errorField: failure,
	}
}

// listOrEmpty is the list as it is, or an empty list for a nil one, so a record never holds null for a list field.
func listOrEmpty(names []string) []string {
	if names == nil {
		return []string{}
	}

	return names
}

// prThreadResolveOutputs are the fields of pr_thread_resolve: the number of the pull request, whether the thread is resolved after the call,
// whether this call resolved it, and the cause of a resolve that failed with failure "return".
func prThreadResolveOutputs(number int, resolved, changed bool, failure string) map[string]any {
	return map[string]any{numberField: number, "resolved": resolved, changedField: changed, errorField: failure}
}

// openOutputs are the fields of pr_open: the number of the pull request, whether this call opened it, and the id of its native stack (empty for a pull request in none).
func openOutputs(r OpenResult) map[string]any {
	return map[string]any{numberField: r.Number, "created": r.Created, "stack": r.Stack}
}

// prStateOutputs are the fields of pr_state: the state of the pull request, OPEN, CLOSED or MERGED.
func prStateOutputs(state string) map[string]any { return map[string]any{stateField: state} }

// prFetchOutputs are the fields of pr_fetch: the head commit of the pull request.
func prFetchOutputs(head string) map[string]any { return map[string]any{headField: head} }

// baseTipOutputs are the fields of base_tip: the tip commit of the base, its tree, and the members of the batch that the run refuses.
func baseTipOutputs(commit, tree string, refused []landing.Outcome) map[string]any {
	return map[string]any{commitField: commit, treeName: tree, refusedField: refused}
}

// landingProofOutputs are the fields of landing_proof: each landed member that the forge cannot show on the base, with the reason.
func landingProofOutputs(unproven []landing.Outcome) map[string]any {
	return map[string]any{unprovenField: unproven}
}

// issueStateOutputs are the fields of issue_state: the state of the issue, OPEN or CLOSED, whether a read ran, and the cause of a failed read.
// A project whose tracker has no issue numbers gives found false, no state and no error.
func issueStateOutputs(state string, found bool, failure string) map[string]any {
	return map[string]any{stateField: state, foundField: found, errorField: failure}
}

// pushOutputs are the fields of push: the head that the branch holds after the push, and the branch. A fork reads the branch to keep out of it.
func pushOutputs(branch, head string) map[string]any {
	return map[string]any{headKeyword: head, branchKeyword: branch}
}

// ciSweepOutputs are the fields of ci_sweep: the ids of the runs that the call canceled, the ids of the runs that it started again, and the failed read or write that ended it early.
func ciSweepOutputs(done ciruns.Result) map[string]any {
	return map[string]any{"cancelled": done.Canceled, "rerun": done.Rerun, errorField: done.Failure} //nolint:misspell // the field name that the workflows read, see the ci_sweep builtin
}

// pushTagOutputs are the fields of push_tag: the tag, and the head that it holds after the push.
func pushTagOutputs(tag, head string) map[string]any {
	return map[string]any{tagKeyword: tag, headKeyword: head}
}

// prHistoryOutputs are the fields of pr_history: the pull requests of the item, an empty list and never null for an item with none.
// When withhold is true, a foreign pull request has no title and no branch other than the branch of the item, and a closing comment that another account wrote is empty.
func prHistoryOutputs(pulls []model.PriorPull, item string, withhold bool) map[string]any {
	listed := append([]model.PriorPull{}, pulls...)

	for i := range listed {
		listed[i].Title = unlessWithheld(listed[i].Title, listed[i].Foreign && withhold)
		listed[i].Branch = unlessWithheld(listed[i].Branch, listed[i].Foreign && withhold && listed[i].Branch != model.ItemBranch(item))
		listed[i].ClosingComment = unlessWithheld(listed[i].ClosingComment, listed[i].ClosingForeign && withhold)
	}

	return map[string]any{pullsField: listed}
}

// prReadOutputs are the fields of pr_read. A pull request that was not found has number 0 and found false, and every list is empty and never null.
func prReadOutputs(facts model.PullFacts) map[string]any {
	return map[string]any{
		foundField: facts.Number != 0, numberField: facts.Number, stateField: facts.State, headField: facts.Head, "draft": facts.Draft, "labels": append([]string{}, facts.Labels...),
		authorField: facts.Author, assigneesField: append([]string{}, facts.Assignees...), "reviewers": append([]string{}, facts.Reviewers...),
		"links": append([]model.IssueLink{}, facts.Links...), "unread": append([]string{}, facts.Unread...),
	}
}

// prReadZeros are the fields that the result of pr_read gained after the first records: no head is known.
func prReadZeros() map[string]any { return map[string]any{headField: ""} }

// issueAssigneesOutputs are the fields of issue_assignees: the logins that hold the issue, an empty list and never null for an issue that nobody holds.
func issueAssigneesOutputs(logins []string) map[string]any {
	return map[string]any{assigneesField: append([]string{}, logins...)}
}

// itemStopOutputs are the fields of item_stop: whether the stop is the stop of the run, which is so for the item of the run.
func itemStopOutputs(recorded bool) map[string]any { return map[string]any{"recorded": recorded} }

// agentOutputs are the fields that every agent call returns. The outputs that the call declares come in addition.
// stop is "turns", "budget" or "context" when a cap ended the run, "timeout" when a timeout ended a call that sets timeout_as_stop, and empty otherwise.
// cost_usd is the total cost in dollars that the agent CLI reported for the run, or 0 when it reported none.
// cost_estimated is true when cost_usd is an estimate that beehest made from the tokens of the run, or the cost cap of a run that ended with no report, and false when the agent CLI reported the cost.
// cost_unknown is true when the run used tokens of a model that has no price, or ended with no report and had no cost cap, so cost_usd holds no dollars for it.
// input_tokens, cached_input_tokens, output_tokens and reasoning_tokens are the token counts that the agent CLI reported for the run, or null for each when it reported none.
// rewrote is true when the commit the run started on is not in the history of the commit it ended on.
// skills lists the skills that the agent called, in the order of the calls. It is an empty list, never null, for a run that called none.
// committed is true when the commit the run ended on is not the commit it started on.
// commit_subject and commit_body are the message of the commit that the engine made for the step. Both are empty when the step wrote no message.
// uncommitted lists the paths with changes that no commit holds after an editing step. It is empty for a clean folder and for a step that may not edit.
// The record holds violations and uncommitted each as one text with one entry on each line, and agentStruct gives a workflow file a list.
func agentOutputs(text, session, transcript, head, violations, stop string, spend agent.Spend, rewrote, committed bool, skills []string) map[string]any {
	out := spendOutputs(spend)
	out[textKeyword], out["session"], out["transcript"], out["head_sha"], out["violations"], out["stop"] = text, session, transcript, head, violations, stop
	out["rewrote"], out["committed"] = rewrote, committed
	out["skills"] = append([]string{}, skills...)
	out[commitSubjectField], out[commitBodyField] = "", ""

	return withZeros(out, agentZeros())
}

// agentZeros are the fields that the result of an agent call gained after the first records: no change without a commit is known.
func agentZeros() map[string]any { return map[string]any{uncommittedField: ""} }

// agentStruct makes the struct that an agent call returns from the outputs it recorded. Each field of workflow.AgentLineFields is a list there,
// one entry for each line of the recorded text, and an empty list for no text. The outputs stay as they are, because they are the record.
func agentStruct(outputs map[string]any) (*starlarkstruct.Struct, error) {
	shown := maps.Clone(withZeros(outputs, agentZeros()))

	for _, field := range workflow.AgentLineFields() {
		lines := []string{}
		if text, _ := shown[field].(string); text != "" { //nolint:errcheck // a missing field reads as no line
			lines = strings.Split(text, "\n")
		}

		shown[field] = lines
	}

	return result(shown)
}

// costField is the output of an agent call that holds the cost of the run in dollars.
const costField = "cost_usd"

// The other outputs of an agent call that describe its cost.
const (
	estimatedField = "cost_estimated"
	unknownField   = "cost_unknown"
)

// The outputs of an agent call that hold the token counts of the run.
const (
	inputCountField     = "input_tokens"
	cachedCountField    = "cached_input_tokens"
	outputCountField    = "output_tokens"
	reasoningCountField = "reasoning_tokens"
)

// spendOutputs are the outputs that hold a cost: the dollars, both marks and the token counts. A run whose CLI reported no counts has none for each count (null in the record),
// which differs from a count of 0.
func spendOutputs(spend agent.Spend) map[string]any {
	out := map[string]any{
		costField: spend.Cost, estimatedField: spend.Estimated, unknownField: spend.Unknown,
		inputCountField: nil, cachedCountField: nil, outputCountField: nil, reasoningCountField: nil,
	}

	if spend.Counted {
		out[inputCountField], out[cachedCountField], out[outputCountField], out[reasoningCountField] = spend.Input, spend.CachedInput, spend.Output, spend.Reasoning
	}

	return out
}

// tokensOf reads the token counts that the outputs of an agent call hold. It reports false for a record that holds no counts: a record made before the counts, and a run whose CLI
// reported none. A count that is no number reads as 0, and a count below 0 reads as 0.
func tokensOf(outputs map[string]any) (agent.Tokens, bool) {
	counted := false

	for _, field := range []string{inputCountField, cachedCountField, outputCountField, reasoningCountField} {
		counted = counted || outputs[field] != nil
	}

	return agent.Tokens{
		Input: recordedTokenCount(outputs[inputCountField]), CachedInput: recordedTokenCount(outputs[cachedCountField]),
		Output: recordedTokenCount(outputs[outputCountField]), Reasoning: recordedTokenCount(outputs[reasoningCountField]),
	}, counted
}

// recordedTokenCount reads a token count that is an int64 on a first run and a float64 or a json.Number on a replay. A value that is no number, is below 0 or is above maxRecordedCount reads as 0 or as maxRecordedCount.
func recordedTokenCount(v any) int64 {
	if n, ok := v.(int64); ok {
		return max(n, 0)
	}

	n, _ := costOf(v)

	return int64(min(max(n, 0), maxRecordedCount))
}

// maxRecordedCount is the largest token count that a record can give: a float64 holds a count above it with a loss, and the conversion of a larger one is undefined.
const maxRecordedCount = 1 << 53

// spendOf reads the cost that the outputs of an agent call hold. A cost that is missing reads as no cost and no mark, as a run that cost nothing does.
// A cost that is there but is no number that costOf can read marks the spend unknown: a silent 0 would hide the spend from the cap.
func spendOf(outputs map[string]any) agent.Spend {
	var (
		cost       float64
		unreadable bool
	)

	unknown, _ := outputs[unknownField].(bool) //nolint:errcheck // a missing mark reads as false

	if raw, present := outputs[costField]; present {
		var readable bool

		cost, readable = costOf(raw)
		unreadable = !readable
	}

	estimated, _ := outputs[estimatedField].(bool) //nolint:errcheck // a missing mark reads as false
	tokens, counted := tokensOf(outputs)

	return agent.Spend{Cost: cost, Estimated: estimated, Unknown: unknown || unreadable, Unreadable: unreadable, Tokens: tokens, Counted: counted}
}

// recordedSpend reads the cost of the recorded output of an agent step through spendOf, the reader of the run cap. An output that is not text, or is not
// the record of a step, marks the spend unreadable: the record holds a cost that cannot be read.
func recordedSpend(output any) agent.Spend {
	text, ok := output.(string)
	if !ok {
		return agent.Spend{Unknown: true, Unreadable: true}
	}

	var step recorded[map[string]any]

	if json.Unmarshal([]byte(text), &step) != nil {
		return agent.Spend{Unknown: true, Unreadable: true}
	}

	return spendOf(step.Outputs)
}

// costOf reads a dollar amount that is a float64 on a first run and a json.Number on a replay. It reports false, with 0 dollars, for a value that is
// no number, and for a number that does not fit a float64.
func costOf(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		cost, err := x.Float64()
		if err != nil {
			return 0, false
		}

		return cost, true
	default:
		return 0, false
	}
}

// floatBits is the bit size of a dollar amount.
const floatBits = 64

// agentFields are the fields that every agent call returns, as the view of a run reads them, except the cost, which only spendOf reads.
// A test decodes agentOutputs into it. The output verdict is declared by the call, so a reader takes it by its name.
type agentFields struct {
	Text       string `json:"text"`
	Session    string `json:"session"`
	Transcript string `json:"transcript"`
	Head       string `json:"head_sha"`
	Violations string `json:"violations"`
	Stop       string `json:"stop"`
	Rewrote    bool   `json:"rewrote"`
	Committed  bool   `json:"committed"`
}

// prFeedbackOutputs are the fields of pr_feedback. A pull request that was not found has number 0 and found false, and every list is empty and never null.
// omitted counts the threads that the filter dropped, and unresolved counts the unresolved threads of the whole pull request that hold the merge, which is the number that the merge counts.
// When withhold is true, a foreign comment and a foreign review have no text.
func prFeedbackOutputs(feedback PullFeedback, filter feedbackFilter, withhold bool) map[string]any {
	threads, open := []feedbackThread{}, 0

	for _, thread := range feedback.Threads {
		if thread.Holds() {
			open++
		}

		if filter.keeps(thread) {
			threads = append(threads, threadRow(thread, withhold))
		}
	}

	return map[string]any{
		foundField: feedback.Number != 0, numberField: feedback.Number, threadsField: threads, reviewsField: reviewRows(feedback.Reviews, withhold),
		omittedField: len(feedback.Threads) - len(threads), unresolvedField: open,
	}
}

// prChecksOutputs are the fields of pr_checks: the pull request that the read judged, the head it judged, the state, whether the head moved during the read,
// the counts of the checks that count, the required names that no check has, and every check. Both lists are empty and never null.
func prChecksOutputs(pull PullChecks, fold checksFold) map[string]any {
	return map[string]any{
		numberField: pull.Number, headField: pull.Head, stateField: fold.State, movedField: pull.Moved, totalField: fold.Total, passedField: fold.Passed, failedField: fold.Failed,
		pendingField: fold.Pending, skippedField: fold.Skipped, missingField: fold.Missing, checksField: fold.Rows,
	}
}

// reviewRows are the rows of the reviews, in the order that the forge gave them. The list is never null.
func reviewRows(reviews []model.Review, withhold bool) []feedbackReview {
	rows := make([]feedbackReview, len(reviews))
	for i, review := range reviews {
		rows[i] = reviewRow(review, withhold)
	}

	return rows
}

// threadRow is the row of a thread. The first comment gives the author, the link and the marks of the thread.
func threadRow(thread model.Thread, withhold bool) feedbackThread {
	row := feedbackThread{ID: thread.ID, Resolved: thread.Resolved, Path: thread.Path, Line: thread.Line, More: thread.More, Comments: make([]feedbackRow, len(thread.Comments))}

	for i, note := range thread.Comments {
		row.Comments[i] = feedbackRow{
			Author: note.Author, Bot: note.Bot, Foreign: note.Foreign(), Text: unlessWithheld(note.Text, withhold && note.Foreign()), URL: note.URL, CreatedAt: note.CreatedAt,
		}
	}

	if len(row.Comments) > 0 {
		row.Author, row.Bot, row.Foreign, row.URL = row.Comments[0].Author, row.Comments[0].Bot, row.Comments[0].Foreign, row.Comments[0].URL
	}

	return row
}

// reviewRow is the row of a review. A review with no text, as the API sends null, has an empty text.
func reviewRow(review model.Review, withhold bool) feedbackReview {
	foreign := review.Foreign()

	return feedbackReview{
		Author: review.User.Login, Bot: model.IsBotLogin(review.User.Login), Foreign: foreign, State: string(review.State), Commit: review.CommitID,
		Text: unlessWithheld(model.Deref(review.Body), withhold && foreign), SubmittedAt: model.Deref(review.SubmittedAt),
	}
}

// remoteBranchOutputs are the fields of remote_branch. A branch that is not on the remote has an empty sha.
func remoteBranchOutputs(read model.RemoteBranch) map[string]any {
	return map[string]any{branchKeyword: read.Branch, foundField: read.Found, "sha": read.SHA, heldField: read.Held, "unread": read.Unread}
}
