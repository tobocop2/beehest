package flow

import "strings"

// builtinDocText is the text of each builtin of the module. A line is `name: text`.
const builtinDocText = `
agent: Run one agent step and return what the agent wrote. Run one agent step and return its result: the outputs that the agent wrote, its session, the skills it called and the cost of the step.
base_tip: Fetch the base branch and return its newest commit. Fetch the base branch and return commit, tree and refused: the tip commit of the base on the forge, its tree, and the members that a run of an own item may not build, each with item and reason. A tip with no commit ends the step.
cancel: End one child run and its children. End one run that spawn or round_pass returned, with its children, and return a flag that is true when this call ended the run. A run that already ended stays as it is.
ci_sweep: Cancel or rerun Actions runs, if the project sets `vars.ci_once`. Cancel or rerun the Actions runs of a branch for a project that sets vars.ci_once, and return two lists, the ids of the runs that it canceled and the ids of the runs that it reran, and error, the failed read or write of the forge that ended the call early or the empty text. A lane branch has each run that is queued or in progress canceled. An integration branch has the runs of other commits canceled, and the runs of the tip canceled until gate_green is true. When gate_green is true, the newest canceled run of each workflow at the tip is rerun once. Only a run that a push or a pull request of this repository started is touched. A run of the commit that the branch is at now is not canceled because tip is old. The trunk is refused for every kind. A repository with no active workflow is left as it is. A forge that has no runs ability gives an error of the step.
closing_references: Find the issues that a text closes. Return the issues that the text closes with a closing keyword, each as #N or owner/repo#N.
command: Run a program as a recorded step and return its stdout, stderr and rc. With host, the program gets files of the repository only with at.
earlier_calls: Count the calls of a step in earlier runs of the item. Return the number of calls of the named step that the earlier runs of the item made.
earlier_reads: Return the results of earlier steps. Return the recorded results of the earlier steps of one kind and name, newest first.
env: Read a variable of the engine environment. The value is recorded, so a replay sees the first value.
facts: Return the facts of the project of the run as a struct.
first_of: Wait for the first of an ended run, a message on a listed topic, or the timeout. Return kind, run, outcome, runs and message.
forbidden_patterns: Find which forbidden patterns a text matches. Return the positions of the forbid_text patterns that a line of the text matches, counted from 1.
gate: Run your tests, or a program that you name, and report if they pass. Run the gate of the project on the pull request of the item, or the program that run names, and return passed, head, tree, report, steps, required, host_loss, host_losses and step. The gate passes when every step passes, or when the program exits with 0.
gather: Wait for child runs and return their results. Wait for the runs that spawn or round_pass returned and return results, one outcome for each run in call order. With fail "raise", the call fails after the first failed run.
hand_off: Mark pull requests ready and wait until each is merged or set aside. Run the guards of merge on each pull request, mark it ready for the owner and watch it until each one is merged, closed, held back or moved. Return merged, rejected, deferred, tip, tree, gates, findings, note, unproven, moved, host_loss and host_losses. Only merged, rejected, deferred, note and moved hold data. It lands nothing itself.
host_teardown: Stop the build host that this chain launched and return down and reason.
host_up: Start the build host of the project, if it is not up. Launch the build host of the project when it is absent and return started and host. started is true only when this call launched the host. A project with a table of host sizes leaves the launch to the first gate, and the result then has started false and deferred true.
integration_pull: Find or open the integration pull request of a round. Find or open the integration pull request of a round, and write its body from the pull requests merged into the round branch. Return number, state and error.
issue_assignees: Return assignees, the logins that hold an issue. An issue that nobody holds gives an empty list, and a read that fails ends the run.
issue_edit: Change the labels or the milestone of an issue or pull request. Add labels, remove labels and set the milestone of an issue or a pull request by its forge number, or of the open pull request of the item, and return number, changed, labels, milestone, added, removed, old_milestone and error. A label or a milestone that is set already writes nothing. A label or a milestone that the repository lacks is refused, and no label is made.
issue_state: Read the state of an issue and return state, found and error. State is OPEN or CLOSED. A read that fails gives found false and the cause in error.
item_comment: Add a comment to an item of the tracker and return the id of the item. In one run, a call with the same key on the same item adds one comment.
item_create: File an item in the tracker and return its id, created and error. In one run, a repeat call with the same key returns the same item with created false. With shared true, the key counts across runs.
item_list: Return the open items of the project in items, in the order of the tracker. Each item has id, severity, hold, parent, assignee, title, labels and foreign.
item_read: Read the item of the run, or its parent. Return the fields, the comments and the parent of the item of the run, or of its parent. The result has found, id, fields, comments, parent and foreign.
item_status: Set the status of an item to open, closed or hold, and return its id and status. A call with the status that the item has changes nothing.
item_stop: Record why an item stopped. Record a stop of an item with a step, an exit code and a reason, and return recorded. The run goes on after the call. A stop of the item of the run shows in the result of the run. A stop of another item changes nothing in the result, and recorded is false.
keep_issues: Find the issues that a line says to keep open. Return the issues of an owner line in the form keep #N, each as #N or owner/repo#N.
landing_proof: Check that each merged pull request is on the base. Check on the forge that each landed member is on the base, and return unproven, the members that the forge cannot show there, each with item and reason.
lease_release: Free a lease that this run holds and return released. A lease that the run does not hold is refused.
lease_take: Hold a named lease of the project across steps. Take a named lease of the project and hold it across the steps that follow, until lease_release or the end of the run. Return acquired, false when the lease stayed with another run for the whole timeout.
merge: Merge a group of pull requests in order. Merge the members of one union in landing order and return merged, rejected, deferred, rest, moved, reason and tip. With a gate that this run recorded, it merges only the union that the gate judged.
next_pass: Queue the next pass of the round. Queue the next pass of the round with the loop state that it carries, and return its id. The pass starts when this run ends with no error. Call it once in a run.
now: Return the wall clock as RFC 3339 text in UTC, with whole seconds.
patched: Let a changed workflow keep the old path for open runs. Mark the first step of a changed workflow file, so an open run keeps its old path.
paths_outside: Return the sorted paths that no glob of allow matches.
pr_checks: Read the checks of the head of a pull request. Read the checks and the commit statuses of the head of the pull request of the item, or of pull request pr, and return number, head, state, moved, total, passed, failed, pending, skipped, missing and checks. The state is "success", "failure" or "pending". The call reads once and never waits. A status that the engine posts has engine true and is not counted. A row is the engine's own only when it is a bare commit status with an engine name that the account of the writer role posted. A check run, which names a workflow or a link, never is, whatever its name, and a row with that name from another account counts like any check. Where the project has no writer role or the forge reports no poster, the name alone decides. An item with no pull request is an error.
pr_closing: Return the issues that a merge would close. Return the issues that merging a pull request closes, as found, issues, forge and error. The pull request is the one with number pr, or the pull request of the item.
pr_comment: Comment on a pull request. Add a comment to the pull request of the item, or to pull request pr, and return number and error. The same key in the same run adds one comment.
pr_edit: Replace the title or the body of the pull request of the item. Replace the title, the body or both of the open pull request of the item, and return number, changed, title, body, old_title, old_body and error. A text that is the same on the forge writes nothing, and an expected text that the forge no longer has is refused. A pull request of another account is refused.
pr_feedback: Read the reviews and review threads of a pull request. Read the review threads and the reviews of the pull request of the item, or of pull request pr, and return found, number, threads, reviews, omitted and unresolved. The keywords select the threads.
pr_fetch: Fetch the head of a pull request. Fetch the head of pull request pr from the remote of the project with the hooks off, and return head. The files of the item folder stay as they are. An agent call with edits = False and at = head reads the files of the pull request. A gate and a command with at = head test it. A fork head is read from refs/pull. A pull request that the remote lacks gives an error of the step. A run of an own item fetches only a pull request of the owner. A pull request of another account, or one whose author cannot be read, gives an error and is not fetched.
pr_history: List every pull request of an item. Return pulls, the pull requests of an item in every state, each with its number, title, state, branch, base, merged_at, closing_comment and foreign. A foreign pull request has no title and no branch, and a closing comment from another account is empty, when the run may not hold foreign text. An item with no pull request gives an empty list.
pr_list: List the open pull requests. Return the open pull requests of the project in pulls, in the order of the forge. Each one has number, branch, base, author, draft, title, labels, review_decision and foreign.
pr_merged: List the pull requests that were merged into a base. Return the newest pull requests merged into a base in pulls, at most 500, each with number, base and the issues that it closes with a keyword in closing.
pr_open: Open the draft pull request of the item. Open the draft pull request of the item once and return number, created and stack. A pull request that is open on the branch of the item is not written again.
pr_read: Read the pull request of an item. Read the pull request of an item and return found, number, state, draft, labels, author, assignees, reviewers, links and unread. An item with no pull request gives found false.
pr_review: Post a review on a pull request, at the commit that you read. Post a review on the pull request of the item, or on pull request pr, at the head that the workflow read, and return number and error. The forge posts nothing when the pull request is not open or its head is not head.
pr_state: Read if a pull request is open, closed or merged. Read the state of pull request pr, open or not, and return state: OPEN, CLOSED or MERGED. A read that fails ends the run.
pr_take: Post a notice on another person's pull request, or take it over. Post a notice on a pull request of another person, or take it after the grace period. Return code, lines and pr, and a refusal ends the item.
pr_thread_resolve: Resolve one review thread. Resolve one review thread of the pull request of the item, or of pull request pr, and return number, resolved, changed and error. A thread that is resolved already changes nothing.
preflight: Read the pull request of the item and return ok, stop, code and reason. A stop is a result and no error. A stop that it finds also ends the item with that code.
progress: Read the values that the child runs published. Read the value that each run that spawn or round_pass returned published under a key, and return a list of structs with item, run, set and value. The call does not wait.
publish: Set the value of a key of this run and return None. A parent run reads the value with progress. A new value replaces the last one.
push: Push a commit to a branch. The engine does it, not the agent. Push a head of the clone of the project to a branch from the engine, and return head and branch. A branch that is at the head already is no error.
push_tag: Push a tag. The push never moves a tag. Push a lightweight tag at a head of the clone of the project from the engine, and return tag and head. The push never moves a tag: a tag that is at the head already is no error, and a tag at another commit stops the step.
recv: Wait for the next message of a topic on the inbox of the run. Return value, sender, id and timed_out, which is true at the deadline.
round_cut: Cut the next round branch. Cut the next round branch at the trunk tip and move the open pull requests of the old branch to it. Return lines, and a refusal ends the item.
round_land: Merge that sync pull request. Merge the sync pull request of a round, pinned to the gated head and the base tip that round_sync recorded. Return state, branch, source, number, head, base_tip and reason.
round_pass: Read the pass of this run and the open runs of its round. Return round, number, id, held, seen, acked, posted and runs. It runs only in a round item.
round_sync: Merge the trunk into the round branch through a pull request. Merge the trunk into a sync branch of the round branch and open a draft sync pull request. Return state, branch, source, number, head, base_tip and reason.
run_read: Return the last run of each item, and the free slots. Return the last run of each item in runs, in the order asked, and the number of free slots of the items queue in free.
sandbox: Make the sandbox value for the sandbox keyword of a command step.
send: Send a message to a parent run, a child run or an item. Put a message on the inbox of the parent run, of a run that spawn or round_pass returned, or of the open run of an item. Return the id of the message.
sleep: Pause the run for a set time. Pause the run for the duration and return a struct with slept, the seconds that this run slept.
spawn: Start items as runs of the same workflow. Start the items as runs of the same workflow file and return runs, a list of structs with item and run. Each run calls the entry function with its item.
stream: Read the agent stream of a child run. Return the entries of the agent stream of a run that spawn or round_pass returned after a cursor, in entries, with next and ended. The call waits up to the timeout for a new entry.
struct: Make a struct from any keywords.
wait: Ask the owner a question and return the answer, or timed_out true at the deadline.
write: Change a system outside the run, with a read-back and an undo. Run a program that changes a system outside the run, with a read-back and an undo, and return its result.
`

// builtinDocs reads the docs of builtinDocText by builtin name.
func builtinDocs() map[string]string {
	docs := map[string]string{}

	for line := range strings.SplitSeq(builtinDocText, "\n") {
		if name, doc, found := strings.Cut(line, ": "); found {
			docs[name] = doc
		}
	}

	return docs
}
