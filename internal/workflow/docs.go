package workflow

import (
	"maps"
	"strings"
)

// The text of each keyword of the builtins. A line is `keyword: text`, or `keyword = default: text` when a call that leaves the keyword out takes a default.
const (
	agentDocs = `
prompt: the path of the prompt file that the agent gets. A relative path starts at the folder of the workflow file.
model: the name of the model, such as "sonnet". A call without a model fails.
runner: the name of the runner that runs the agent.
inputs: a dict of values that the prompt template reads.
outputs: the names, or the JSON Schemas, of the fields that the agent writes to its output file.
pin: a commit id. The step starts only when the head of the work tree equals it.
resume: the session of an earlier agent step, such as impl.session.
allow_paths: the globs of the paths that the step may change.
output_tries = 1: the number of tries to get a valid output file. It is 1 or more.
edits = True: true when the step may change files. False makes the step read-only.
label: free text that shows in the status line and the ledger. It never changes what the step does.
timeout: a duration text such as "10m" that limits the whole run. No value sets no limit.
idle_timeout: a duration text that limits the time with no output from the agent.
timeout_as_stop = False: true makes a run that timeout or idle_timeout ended a result with the stop "timeout". False makes it a failed step.
max_budget_usd: the cap of the step in dollars. 0 means no cap.
max_context_percent: the share of the context window from 0 to 100 at which the step stops. 0 means no limit.
sandbox: the sandbox of the step, as sandbox(network = [...]) or None.
name: the suffix of the name of the step in the record.
data: a dict that the engine writes to the data file that the prompt names.
skill: the name of a skill folder that the agent CLI loads before the first turn.
subagents = False: true when the agent may start subagents. False takes the subagent tools of the agent CLI away.
at: the head that a pr_fetch of this run returned. The step runs in a read-only checkout of the pull request at that commit. Any other commit is refused, and so is a step that may edit. After a pr_fetch, a call with edits = False needs at. An empty text reads the item folder.
sole_output: the name in outputs that may stand alone. When the agent writes a text in it that is not blank, it may leave out the other outputs, and each one it left out is an empty text.
output_check: a function of one argument, the result of the step. It returns an empty text for good outputs, else what is wrong with them. A reason refuses the output file, so the next try corrects it. It calls no builtin but struct.
fallback: a dict {"model": text, "runner": text, "free": True}. The step runs on that free model and runner while the usage window of its own runner is spent.
`
	commandDocs = `
run: the program and its arguments, as a list of text.
host: the build host that runs the program. Any text that is not empty selects it: the host that host_up chose, or the default host of the project. No value runs the program on this machine.
stdin: the text that the program reads on its standard input.
env: a dict of text that the program gets as environment variables.
timeout: a duration text that limits the program.
stop_on_rc: the list of exit codes, from 1 to 255, that end the item.
max_new_processes: the cap of the tasks that the program starts, from 1 to 100000.
slots: the name of the slot class that limits the host jobs of one kind. It needs host.
sandbox: the sandbox of the program, as sandbox(network = [...]) or None.
at: the head that a gate or a pr_fetch of this run returned. The program runs in a checkout at that commit, and with host in a clone on the build host. Any other commit is refused. After a pr_fetch, a call needs at. An empty text runs the program in the item folder.
name: the suffix of the name of the step in the record.
retries = 0: the number of new tries after a failed try, from 0 to 10.
backoff: the wait before the first retry, as a duration text. It needs retries.
failure = "raise": "raise" ends the run on an error of the step. "return" gives the error in the result.
`
	writeDocs = `
run: the program that changes a system outside the run, as a list of text.
read_back: a program that checks if the write is done. It exits with 0 when it is.
undo: a program that reverts the write if main fails.
stdin: the text that the program reads on its standard input.
env: a dict of text that the program gets as environment variables.
timeout: a duration text that limits the program.
name: the suffix of the name of the step in the record.
retries = 0: the number of new tries after a failed try, from 0 to 10.
backoff: the wait before the first retry, as a duration text. It needs retries.
`
	waitDocs = `
question: the question that the wait shows to the owner.
timeout: a duration text. The wait ends with timed_out true at the deadline. No value waits with no deadline.
to: the names of the people who answer.
quorum = 1: the number of people in to who must answer.
choices: the closed set of texts that an answer may be.
remind: the shares of the timeout, each above 0 and below 1, at which the wait reminds the people.
name: the suffix of the name of the step in the record.
schema: a JSON Schema that each answer must fit.
holds: the id of the item that the wait puts on hold once it is open. It needs to, choices or schema.
via: the number of the pull request or issue whose comments answer the people in to. It needs to, and to needs it.
`
	valueDocs = `
sleep.duration: how long the run sleeps, as a duration text such as "90s". It is above zero.
sleep.name: the suffix of the name of the step in the record.
env.name: the name of the environment variable to read.
env.default: the text to return when the variable is not set.
earlier_calls.call: the name of the call to count.
earlier_calls.name: the suffix of the name of the step in the record.
earlier_reads.kind: the kind of step to read, pr_closing or wait. A read of wait also has the title and the body of the item that its run read.
earlier_reads.name: the name of the steps to read.
earlier_reads.item: the item whose runs are read. It is the item of the run when left out.
earlier_reads.own_run = False: true when the steps of the calling run come first.
host_up.host: the name of a host that build_host of the project declares. The first one is the default.
host_up.name: the suffix of the name of the step in the record.
host_teardown.host: the name of the host to stop. It is the host that host_up recorded when left out.
host_teardown.name: the suffix of the name of the step in the record.
lease_take.lease: the name of the lease. Two runs of one project that name the same lease never hold it at once. It holds letters, digits, dots, dashes and underscores.
lease_take.timeout: how long the call waits for the lease, as a duration text such as "10m". It is above zero. The default is 30m. A call that waits this long returns acquired false.
lease_take.name: the suffix of the name of the step in the record.
lease_release.lease: the name of the lease that this run holds.
lease_release.name: the suffix of the name of the step in the record.
paths_outside.allow: the list of globs that the paths may match.
paths_outside.paths: the list of paths to compare with allow.
closing_references.text: the text to read for closing keywords.
keep_issues.text: the owner line that keeps issues, as keep #N.
forbidden_patterns.text: the text to test, line by line.
forbidden_patterns.forbid_text: the list of RE2 patterns to test the text with.
patched.name: the name of the patch, such as "plan-first".
sandbox.network: the list of hosts that the program may reach.
`
	// The keywords of the builtins that need a repository, a tracker or child runs. A line is `builtin.keyword: text`.
	moduleDocs = `
gate.run: the program to run as the gate, as a list of text. The gate passes when the program exits with 0. No value runs the gate of the project.
gate.host: used with run only. Any text that is not empty runs the program on the build host: the host that host_up chose, or the default host of the project. No value runs the program on this machine. A gate with no run takes its host from the project.
gate.timeout: a duration text that limits the program that run names. A gate with no run ignores it.
gate.head: the head of the pull request that the gate runs for. It is the head on the forge when left out. A gate of a newer head stops this gate. It does not choose the commit that the gate tests: that is the head of the item folder, or the commit in at.
gate.base: the base branch of a candidate head. Each step gets the variables BEEHEST_BASE and BEEHEST_BASE_SHA, and the pin file is read from this branch.
gate.pin_base: the branch that the pin file is read from. It wins over base for the pin file and turns on no check of a candidate.
gate.at: the head that a pr_fetch of this run returned. The gate tests that commit and reports it. Any other commit is refused, and so is a call with run and host. After a pr_fetch, a gate needs at. An empty text tests the item folder.
gate.name: the suffix of the name of the step in the record.
merge.members: the members of the union in landing order, each as struct(item = ..., head = ...) with the required field closes, a list of issue numbers (closes = [] for none), and the optional fields kept, closing and own_draft. No item appears twice.
merge.base: the base branch that the members merge into.
merge.repo: the repository that holds the pull requests.
merge.gate: the result of a gate call of this run on the union. The call fails when the value is no gate of this run, and when the gate gave no verdict. A gate with a failed step rejects every member and merges none.
merge.hold: the label that holds a pull request. A member with this label is refused.
merge.own: a dict with logins and emails that name the own identity of the run, as {"logins": [...], "emails": [...]}.
merge.forbid_text: the list of RE2 patterns that no line of the body or of a commit message may match.
merge.name: the name of the call. It makes the step names unique, so each call of a run needs its own.
hand_off.prs: the pull requests to hand over, each as struct(item = ..., head = ..., closes = [...]). The list is not empty, and each member needs closes.
hand_off.base: the base branch of the pull requests.
hand_off.repo: the repository that holds the pull requests.
hand_off.own: a dict with logins and emails that name the own identity of the run, as {"logins": [...], "emails": [...]}. A commit of a pull request of ours with another address is refused.
hand_off.hold: the label that holds a pull request. A member with this label is refused.
hand_off.forbid_text: the list of RE2 patterns that no line of the body or of a commit message may match.
hand_off.name: the name of the call. It makes the step names unique, so each call of a run needs its own.
pr_comment.text: the text of the comment. It is not empty.
pr_comment.key: the key that makes the call safe to repeat. The engine joins it to the id of the run, so the same key adds one comment within one run.
pr_comment.pr: the number of the pull request. It is the pull request of the item when left out.
pr_comment.failure: "raise" ends the run when the post fails. "return" gives the cause in the field error.
pr_comment.forbid_text: the list of RE2 patterns that no line of the text may match.
pr_comment.name: the suffix of the name of the step in the record.
pr_review.head: the full 40-character commit id that the review stands for. The forge posts nothing when the head of the pull request is another.
pr_review.event: the kind of review: "approve", "request_changes" or "comment".
pr_review.text: the text of the review. It is not empty.
pr_review.key: the key that makes the call safe to repeat. The engine joins it to the id of the run, so the same key posts one review within one run.
pr_review.pr: the number of the pull request. It is the pull request of the item when left out.
pr_review.failure: "raise" ends the run when the post fails. "return" gives the cause in the field error.
pr_review.forbid_text: the list of RE2 patterns that no line of the text may match.
pr_review.name: the suffix of the name of the step in the record.
pr_edit.title: the new title of the open pull request of the item. An empty title leaves the title alone.
pr_edit.body: the new body of the open pull request of the item, written as given. An empty body leaves the body alone.
pr_edit.expect_title: the title that the workflow read. The call is refused when the title on the forge is neither this text nor the new title. It needs title.
pr_edit.expect_body: the body that the workflow read. The call is refused when the body on the forge is neither this text nor the new body. It needs body. A line ending of CRLF equals LF in the compare.
pr_edit.failure: "raise" ends the run when the edit fails. "return" gives the cause in the field error.
pr_edit.forbid_text: the list of RE2 patterns that no line of the title or the body may match.
pr_edit.name: the suffix of the name of the step in the record.
pr_checks.pr: the number of the pull request. It is the pull request of the item when left out.
pr_checks.require: the names of the checks that must be present. A name that no check has, or whose checks are all skipped, leaves the state pending, and the result lists it in missing.
pr_checks.name: the suffix of the name of the step in the record.
pr_feedback.pr: the number of the pull request. It is the pull request of the item when left out.
pr_feedback.authors: the logins whose threads the call keeps. A thread of a listed login stays when its state fits the state keyword, and a thread of any other login goes.
pr_feedback.bots: true keeps the threads that a bot started, and false drops them. It is true when left out. A list in authors replaces it.
pr_feedback.state: the threads to keep: "unresolved", "resolved" or "all". The call keeps the unresolved threads by default.
pr_feedback.name: the suffix of the name of the step in the record.
pr_thread_resolve.thread: the id of the thread, as pr_feedback gave it. It is not empty.
pr_thread_resolve.pr: the number of the pull request. It is the pull request of the item when left out.
pr_thread_resolve.failure: "raise" ends the run when the resolve fails. "return" gives the cause in the field error.
pr_thread_resolve.name: the suffix of the name of the step in the record.
pr_history.item: the item whose pull requests the call reads. It is the item of the run when left out.
pr_history.name: the suffix of the name of the step in the record.
pr_open.title: the title of the pull request. It is not empty.
pr_open.base: the base branch of the pull request. A parent that has an open pull request replaces it with the branch of the parent.
pr_open.body: the body of the pull request, written as given. A pull request that is open keeps its body.
pr_open.parent: the id of the item that this item depends on. When its pull request is open, the base is the branch of the parent, and the pull request links into the stack of the parent if the forge has native stacks. A parent that merged links nothing. A parent with no pull request fails the call.
pr_open.forbid_text: the list of RE2 patterns that no line of the title or the body may match.
pr_open.name: the suffix of the name of the step in the record.
remote_branch.id: the id of the item whose branch the call reads. It is the item of the run when left out.
remote_branch.name: the suffix of the name of the step in the record.
pr_read.id: the id of the item whose pull request the call reads. It is the item of the run when left out.
pr_read.name: the suffix of the name of the step in the record.
pr_fetch.pr: the number of the pull request whose head the call fetches. It is 1 or more.
pr_fetch.name: the suffix of the name of the step in the record.
pr_state.pr: the number of the pull request to read. It is 1 or more.
pr_state.name: the suffix of the name of the step in the record.
issue_assignees.repo: the repository that holds the issue. It is the repository of the project when left out.
issue_assignees.number: the number of the issue. It is 1 or more.
issue_assignees.name: the suffix of the name of the step in the record.
issue_edit.number: the number of the issue or the pull request in the repository of the project. It is the open pull request of the item when left out.
issue_edit.add: the list of label names to put on. A label that is on already writes nothing. A name is compared without case. A name that the repository has no label of is refused.
issue_edit.remove: the list of label names to take off. A label that is not on writes nothing. A name is compared without case. A label may not be in add and in remove.
issue_edit.milestone: the title of the milestone to set, open or closed. A title that no milestone of the repository has is refused. An empty title leaves the milestone alone.
issue_edit.copy_from: the number of an issue or a pull request in the repository of the project. Its labels are added and its milestone is set, unless milestone is given. No label is removed.
issue_edit.failure: "raise" ends the run when the edit fails. "return" gives the cause in the field error.
issue_edit.forbid_text: the list of RE2 patterns that no label to add and no milestone title may match.
issue_edit.name: the suffix of the name of the step in the record.
issue_state.number: the number of the issue. It is 1 or more.
issue_state.name: the suffix of the name of the step in the record.
base_fetch.base: the name of the branch on the remote, such as main. The next steps read it as origin/<base>.
base_fetch.name: the suffix of the name of the step in the record.
base_tip.base: the name of the base branch to read.
base_tip.members: the item ids of the pull requests that the run folds onto the tip, or an empty list when it folds none. A call with no members is refused. A member whose pull request another account wrote, that has no pull request, or whose author cannot be read is refused. A run pinned to a build host with credentials = "none" refuses none.
base_tip.name: the suffix of the name of the step in the record.
landing_proof.base: the base branch that the members landed on.
landing_proof.start: the tip of the base before the landing, as a struct with commit and tree, such as the result of base_tip.
landing_proof.end: the tip of the base after the landing, as a struct with commit and tree.
landing_proof.landed: the members that landed, each as struct(item = ..., head = ...). An empty list reads nothing.
landing_proof.name: the suffix of the name of the step in the record.
pr_closing.item: the item whose pull request the call reads. It is the item of the run when both item and pr are left out. Do not pass it with pr.
pr_closing.pr: the number of the pull request to read. A failed read gives its cause in error. Do not pass it with item.
pr_closing.name: the suffix of the name of the step in the record.
preflight.head: the full 40-character commit id that the caller expects. A pull request with another head stops with head moved. An empty value checks nothing, and a value of another length is refused.
preflight.base: the base branch that the caller gated against. A pull request that targets another branch stops with base changed. An empty value checks nothing.
preflight.id: the id of the item whose pull request the call reads. It is the item of the run when left out.
preflight.name: the suffix of the name of the step in the record.
preflight.stacked_on: the branch of the open parent of a stacked pull request. A pull request that targets it passes the check of base too, because the forge moves the pull request to base when the parent merges. The call reads it only with base.
push.branch: the name of the branch to push to. It is not empty.
push.head: the commit of the clone to push. It is not empty.
push.expect: the commit that the branch must hold now. The push then carries a lease on it. No value allows a new branch or a fast forward only.
push.name: the suffix of the name of the step in the record.
push_tag.tag: the name of the tag to push, with no refs/tags/ prefix. It is not empty. Git refuses a name that is not valid.
push_tag.head: the full 40-character commit id of the clone that the tag names, in lower-case hexadecimal.
push_tag.name: the suffix of the name of the step in the record.
ci_sweep.branch: the name of the branch whose Actions runs the call reads. It is not empty.
ci_sweep.kind: the kind of the branch: "lane", "integration" or "trunk".
ci_sweep.tip: the full 40-character commit id at the tip of the branch. An integration branch needs it.
ci_sweep.gate_green: true when the host gate at the tip is green. It is false when left out.
ci_sweep.name: the suffix of the name of the step in the record.
item_comment.id: the id of the item to comment on. It is not empty.
item_comment.text: the text of the comment. It is not empty.
item_comment.key: the key that makes the call safe to repeat. The engine joins it to the id of the run. It is not empty.
item_comment.forbid_text: a list of RE2 patterns. The call fails before it posts when one matches a line of the text.
item_comment.name: the suffix of the name of the step in the record.
item_create.title: the title of the item. It is not empty.
item_create.key: the key that makes the call safe to repeat. The engine joins it to the id of the run unless shared is true. It is not empty.
item_create.body: the body text of the item.
item_create.parent: the id of the parent item.
item_create.assignee: the login of the person that the item goes to.
item_create.severity: the severity label, one of P0, P1, P2 and P3. No value files the item with no severity.
item_create.operator: true marks the item as one that only the operator resolves. A tracker with no labels refuses it.
item_create.failure: "raise" ends the run when the tracker or forbid_text refuses the item. "return" gives the cause in the field error.
item_create.forbid_text: a list of RE2 patterns. The call refuses the text and files no item when one matches a line of the title or of the body.
item_create.shared: true uses the key as it is, so every run of this engine that gives the same key gets the same item.
item_create.name: the suffix of the name of the step in the record.
item_list.label: the label that an item must carry. No value lists every open item.
item_list.name: the suffix of the name of the step in the record.
item_read.of: "self" reads the item of the run, and "parent" reads its parent. The default is "self".
item_read.name: the suffix of the name of the step in the record.
item_status.id: the id of the item. It is not empty.
item_status.status: the new status: "open", "closed" or "hold".
item_status.name: the suffix of the name of the step in the record.
item_stop.step: the name of the step that shows as the stop in the result of the run. It is not empty.
item_stop.code: the exit code of the stop, 1 or more.
item_stop.reason: the text that shows as the reason of the stop. It is not empty.
item_stop.id: the id of the item to stop. The item of the run is the default. A stop of another item changes nothing in the result of the run.
item_stop.name: the suffix of the name of the step in the record.
pr_list.base: the base branch of the pull requests. No value lists every open pull request.
pr_list.name: the suffix of the name of the step in the record.
pr_merged.base: the base branch that the pull requests merged into. It is not empty.
pr_merged.name: the suffix of the name of the step in the record.
progress.runs: the runs that spawn or round_pass returned in this run. A run that neither call returned fails the call.
progress.key: the key to read, as publish set it. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A key that starts with "beehest." is reserved.
progress.name: the suffix of the name of the step in the record.
publish.key: the key to set. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A key that starts with "beehest." is reserved.
publish.value: the value to publish. It must be JSON-safe and at most 65536 bytes as JSON.
publish.name: the suffix of the name of the step in the record.
recv.topic: the topic to wait on. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A topic that starts with "beehest." is reserved.
recv.timeout: a duration text such as "10m". It is above zero. The wait ends with timed_out true at the deadline.
recv.name: the suffix of the name of the step in the record.
run_read.items: the list of item ids to read.
run_read.name: the suffix of the name of the step in the record.
send.to: the receiver: "parent", "item:<id>" with the id of an item, or a run that spawn or round_pass returned.
send.topic: the topic of the message. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A topic that starts with "beehest." is reserved.
send.value: the value of the message. It must be JSON-safe and at most 65536 bytes as JSON.
send.name: the suffix of the name of the step in the record.
stream.run: a run that spawn or round_pass returned in this run.
stream.after: the next of an earlier call. The empty text starts at the first entry.
stream.timeout: a duration text such as "5s". It is above zero. The call waits at most this long for a new entry.
stream.name: the suffix of the name of the step in the record.
cancel.run: one run from the result of spawn, or one run that round_pass returned. A run that neither call returned in this run fails the call.
cancel.name: the suffix of the name of the step in the record.
first_of.runs: the result of spawn or round_pass, or a list of its runs. A run that neither call returned in this run fails the call. A run that an earlier first_of call returned does not win again.
first_of.topics: the topics of the messages to wait for. A message on one of them ends the call with kind "message".
first_of.timeout: a duration text above zero. The call returns kind "timer" at this time. No value waits with no deadline.
first_of.name: the suffix of the name of the step in the record.
gather.runs: the result of spawn or round_pass, or a list of its runs. A run that neither call returned in this run fails the call.
gather.fail: "return" gives every outcome to the workflow. "raise" cancels the open runs at the first failed run and then fails the call. The call uses "return" when left out.
gather.timeout: a duration text above zero that limits the wait of the whole group. No value waits with no deadline.
gather.on_timeout: "cancel" cancels the runs that are still open at the timeout. "return" leaves them open. It needs timeout, and the call uses "cancel" when left out.
gather.name: the suffix of the name of the step in the record.
spawn.items: the ids of the items to start, as a list of text. Each item is in the list once, and the item of this run is not in it.
spawn.entry: the function of the workflow file that each run calls with its item. The call uses "main" when left out.
spawn.base: the branch at which the worktree of each run is cut. The call uses the base of the round item when left out. For a round item it must equal the base of the round.
spawn.name: the suffix of the name of the step in the record.
spawn.retries: the number of times that gather or first_of starts a run again after it fails, from 0 to 10. A run that was canceled by hand is not started again. The call uses 0 when left out.
spawn.on_open: what the call does with an item that has an open run. "join" fails the call, except that a resumed run goes on with an open run that it spawned itself. "replace" cancels the open run with its children and starts the next attempt. The call uses "join" when left out.
spawn.again: with true, an item whose last run succeeded starts its next attempt, and with false the call reuses that run and starts nothing. Use true for an item that a queue read as ready. The call uses false when left out.
round_cut.old: the name of the old round branch. The open pull requests that target it move to the new branch.
round_cut.new: the name of the new round branch, such as round-ii. The text after its last dash is the number of the round and is not empty.
round_cut.pr: the number of the integration pull request of the old round. It is above 0, and the cut is refused until it is merged.
round_cut.trunk: the name of the trunk branch. The new round branch starts at its tip.
round_cut.name: the suffix of the name of the step in the record.
round_land.pr: the number of the sync pull request, above 0.
round_land.head: the commit id that the gate ran on. The landing merges only this head.
round_land.base_tip: the tip of the round branch that round_sync recorded. The landing is stale if the branch moved.
round_land.gate: the result of an earlier gate call that passed on head. The landing then posts the gate status on that head. No value posts none.
round_land.name: the suffix of the name of the step in the record.
round_sync.base: the name of the round branch.
round_sync.trunk: the name of the trunk branch. The call writes nothing when the trunk has no commit that base lacks.
round_sync.name: the suffix of the name of the step in the record.
integration_pull.base: the name of the round branch.
integration_pull.into: the name of the trunk branch that the integration pull request targets.
integration_pull.pr: the number of the integration pull request. No value finds it, and a round item uses the number that its round recorded.
integration_pull.title: the title text, where {count} stands for the number of item pull requests merged into the round branch. No value leaves the title as it is.
integration_pull.failure: "raise" stops the item when the forge refuses a write. "return" gives the cause in the field error.
integration_pull.forbid_text: the list of RE2 patterns that no title in the body may match. A title that matches is left out.
integration_pull.name: the suffix of the name of the step in the record.
pr_take.pr: the number of the pull request, above 0.
pr_take.me: the login that takes the pull request. The take adds it as assignee.
pr_take.idle: the hours with no activity after which the pull request counts as idle, as text such as "24".
pr_take.grace: the hours to wait after the notice before a take, as text such as "24".
pr_take.step: "apply" posts the notice once. "take" takes the pull request when the rules and the grace period allow it.
pr_take.name: the suffix of the name of the step in the record.
round_pass.name: the suffix of the name of the step in the record.
next_pass.held: the text of the item that the loop holds. It reaches the next pass in the held field of round_pass.
next_pass.seen: a whole number that reaches the next pass in the seen field of round_pass.
next_pass.acked: a whole number that reaches the next pass in the acked field of round_pass.
next_pass.posted: a list of text that reaches the next pass in the posted field of round_pass.
next_pass.name: the suffix of the name of the step in the record.
`
)

// KeywordDoc is the text of a keyword and the default that a call takes when it leaves the keyword out. Default is "" when the keyword has none.
type KeywordDoc struct {
	Doc     string
	Default string
}

// Docs holds the docs of the keywords of the builtins by builtin name and keyword.
type Docs map[string]map[string]KeywordDoc

// KeywordDocs parses the doc texts into the docs of the builtins. A caller that describes many builtins calls it once and passes the value to Described.
func KeywordDocs() Docs {
	docs := Docs{
		agentName: parseDocs(agentDocs), commandName: parseDocs(commandDocs), writeName: parseDocs(writeDocs), waitName: parseDocs(waitDocs),
	}

	dotted := parseDocs(valueDocs)
	maps.Copy(dotted, parseDocs(moduleDocs))

	for key, entry := range dotted {
		name, keyword, _ := strings.Cut(key, ".")
		if docs[name] == nil {
			docs[name] = map[string]KeywordDoc{}
		}

		docs[name][keyword] = entry
	}

	return docs
}

// parseDocs reads the lines of a doc text. A line that holds no ": " reads as no entry.
func parseDocs(text string) map[string]KeywordDoc {
	out := map[string]KeywordDoc{}

	for line := range strings.SplitSeq(text, "\n") {
		head, doc, found := strings.Cut(line, ": ")
		if !found {
			continue
		}

		name, def, _ := strings.Cut(head, " = ")
		out[name] = KeywordDoc{Doc: doc, Default: def}
	}

	return out
}

// Described returns the params with the doc and the default of each keyword that has an entry in all.
func Described(all Docs, builtin string, params []Param) []Param {
	docs := all[builtin]

	for i, p := range params {
		entry := docs[p.Name]
		params[i].Doc, params[i].Default = entry.Doc, entry.Default
	}

	return params
}
