# Building blocks

A workflow file is a [Starlark](https://github.com/google/starlark-go/blob/master/doc/spec.md) program, and this page lists the calls that beehest adds to it. beehest writes the list from its code, so the list matches the code of the same version.

Each block takes its arguments by name, and some take the first ones by position. The [workflow API](design/workflow-api.md) gives the rules of the language, and [workflow files](design/workflow-files.md) says which steps are not safe to repeat after a crash.

The blocks of the group [Rounds](design/workflow-api.md#the-functions-that-serve-rounds) serve the rounds of the [remediation example](../examples/remediation) and can change in any release. The rest of the workflow API is the promise of v0.1.

<!-- blocks:begin, written by make docs-blocks -->
## The groups

- Do work: [`agent`](#agent), [`command`](#command), [`gate`](#gate), [`write`](#write), [`sandbox`](#sandbox), [`host_up`](#host_up), [`host_teardown`](#host_teardown)
- Wait and talk: [`wait`](#wait), [`sleep`](#sleep), [`send`](#send), [`recv`](#recv), [`publish`](#publish), [`progress`](#progress), [`stream`](#stream)
- Run many: [`spawn`](#spawn), [`gather`](#gather), [`first_of`](#first_of), [`cancel`](#cancel), [`run_read`](#run_read), [`lease_take`](#lease_take), [`lease_release`](#lease_release)
- Deliver: [`push`](#push), [`pr_open`](#pr_open), [`pr_review`](#pr_review), [`merge`](#merge), [`pr_checks`](#pr_checks), [`pr_feedback`](#pr_feedback), [`pr_thread_resolve`](#pr_thread_resolve), [`pr_comment`](#pr_comment), [`pr_edit`](#pr_edit), [`pr_read`](#pr_read), [`pr_state`](#pr_state), [`pr_fetch`](#pr_fetch), [`pr_list`](#pr_list), [`pr_merged`](#pr_merged), [`pr_history`](#pr_history), [`remote_branch`](#remote_branch), [`pr_closing`](#pr_closing), [`preflight`](#preflight), [`push_tag`](#push_tag), [`base_tip`](#base_tip)
- Items and issues: [`item_read`](#item_read), [`item_list`](#item_list), [`item_create`](#item_create), [`item_comment`](#item_comment), [`item_status`](#item_status), [`item_stop`](#item_stop), [`issue_state`](#issue_state), [`issue_edit`](#issue_edit), [`issue_assignees`](#issue_assignees), [`keep_issues`](#keep_issues), [`closing_references`](#closing_references)
- Rounds (can change in any release): [`round_pass`](#round_pass), [`next_pass`](#next_pass), [`round_cut`](#round_cut), [`round_sync`](#round_sync), [`round_land`](#round_land), [`integration_pull`](#integration_pull), [`pr_take`](#pr_take), [`ci_sweep`](#ci_sweep), [`hand_off`](#hand_off), [`landing_proof`](#landing_proof)
- Read the run and match text: [`facts`](#facts), [`env`](#env), [`now`](#now), [`earlier_calls`](#earlier_calls), [`earlier_reads`](#earlier_reads), [`patched`](#patched), [`struct`](#struct), [`paths_outside`](#paths_outside), [`forbidden_patterns`](#forbidden_patterns)

## Do work

### agent

Run one agent step and return its result: the outputs that the agent wrote, its session, the skills it called and the cost of the step.

```starlark
agent(prompt, model)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `prompt` | text | Yes |  | the path of the prompt file that the agent gets. A relative path starts at the folder of the workflow file. |
| `model` | text | Yes |  | the name of the model, such as "sonnet". A call without a model fails. |
| `runner` | text |  |  | the name of the runner that runs the agent. |
| `inputs` | dict |  |  | a dict of values that the prompt template reads. |
| `outputs` | list |  |  | the names, or the JSON Schemas, of the fields that the agent writes to its output file. |
| `pin` | text |  |  | a commit id. The step starts only when the head of the work tree equals it. |
| `resume` | text |  |  | the session of an earlier agent step, such as impl.session. |
| `allow_paths` | list |  |  | the globs of the paths that the step may change. |
| `output_tries` | int |  | `1` | the number of tries to get a valid output file. It is 1 or more. |
| `edits` | bool |  | `True` | true when the step may change files. False makes the step read-only. |
| `label` | text |  |  | free text that shows in the status line and the ledger. It never changes what the step does. |
| `timeout` | text |  |  | a duration text such as "10m" that limits the whole run. No value sets no limit. |
| `idle_timeout` | text |  |  | a duration text that limits the time with no output from the agent. |
| `timeout_as_stop` | bool |  | `False` | true makes a run that timeout or idle_timeout ended a result with the stop "timeout". False makes it a failed step. |
| `max_budget_usd` | any |  |  | the cap of the step in dollars. 0 means no cap. |
| `max_context_percent` | int |  |  | the share of the context window from 0 to 100 at which the step stops. 0 means no limit. |
| `sandbox` | any |  |  | the sandbox of the step, as sandbox(network = [...]) or None. |
| `name` | text |  |  | the suffix of the name of the step in the record. |
| `data` | dict |  |  | a dict that the engine writes to the data file that the prompt names. |
| `skill` | text |  |  | the name of a skill folder that the agent CLI loads before the first turn. |
| `fallback` | dict |  |  | a dict {"model": text, "runner": text, "free": True}. The step runs on that free model and runner while the usage window of its own runner is spent. |
| `subagents` | bool |  | `False` | true when the agent may start subagents. False takes the subagent tools of the agent CLI away. |
| `at` | text |  |  | the head that a pr_fetch of this run returned. The step runs in a read-only checkout of the pull request at that commit. Any other commit is refused, and so is a step that may edit. After a pr_fetch, a call with edits = False needs at. An empty text reads the item folder. |
| `sole_output` | text |  |  | the name in outputs that may stand alone. When the agent writes a text in it that is not blank, it may leave out the other outputs, and each one it left out is an empty text. |
| `output_check` | any |  |  | a function of one argument, the result of the step. It returns an empty text for good outputs, else what is wrong with them. A reason refuses the output file, so the next try corrects it. It calls no builtin but struct. |

Returns: `text`, `session`, `transcript`, `head_sha`, `violations`, `stop`, `cost_usd`, `cost_estimated`, `cost_unknown`, `input_tokens`, `cached_input_tokens`, `output_tokens`, `reasoning_tokens`, `rewrote`, `committed`, `skills`, `commit_subject`, `commit_body`, `uncommitted`.

### command

Run a program as a recorded step and return its stdout, stderr and rc. With host, the program gets files of the repository only with at.

```starlark
command(run)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `run` | list | Yes |  | the program and its arguments, as a list of text. |
| `host` | text |  |  | the build host that runs the program. Any text that is not empty selects it: the host that host_up chose, or the default host of the project. No value runs the program on this machine. |
| `stdin` | text |  |  | the text that the program reads on its standard input. |
| `env` | dict |  |  | a dict of text that the program gets as environment variables. |
| `timeout` | text |  |  | a duration text that limits the program. |
| `stop_on_rc` | list |  |  | the list of exit codes, from 1 to 255, that end the item. |
| `max_new_processes` | int |  |  | the cap of the tasks that the program starts, from 1 to 100000. |
| `slots` | text |  |  | the name of the slot class that limits the host jobs of one kind. It needs host. |
| `sandbox` | any |  |  | the sandbox of the program, as sandbox(network = [...]) or None. |
| `at` | text |  |  | the head that a gate or a pr_fetch of this run returned. The program runs in a checkout at that commit, and with host in a clone on the build host. Any other commit is refused. After a pr_fetch, a call needs at. An empty text runs the program in the item folder. |
| `name` | text |  |  | the suffix of the name of the step in the record. |
| `retries` | int |  | `0` | the number of new tries after a failed try, from 0 to 10. |
| `backoff` | text |  |  | the wait before the first retry, as a duration text. It needs retries. |
| `failure` | text |  | `"raise"` | "raise" ends the run on an error of the step. "return" gives the error in the result. |

Returns: `stdout`, `stderr`, `rc`, `attempts`, `error`.

### gate

Run the gate of the project on the pull request of the item, or the program that run names, and return passed, head, tree, report, steps, required, host_loss, host_losses, step and failure. The gate passes when every step passes, or when the program exits with 0.

```starlark
gate()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `run` | list |  |  | the program to run as the gate, as a list of text. The gate passes when the program exits with 0. No value runs the gate of the project. |
| `host` | text |  |  | used with run only. Any text that is not empty runs the program on the build host: the host that host_up chose, or the default host of the project. No value runs the program on this machine. A gate with no run takes its host from the project. |
| `timeout` | text |  |  | a duration text that limits the program that run names. A gate with no run ignores it. |
| `head` | text |  |  | the head of the pull request that the gate runs for. It is the head on the forge when left out. A gate of a newer head stops this gate. It does not choose the commit that the gate tests: that is the head of the item folder, or the commit in at. |
| `base` | text |  |  | the base branch of a candidate head. Each step gets the variables BEEHEST_BASE and BEEHEST_BASE_SHA, and the pin file is read from this branch. |
| `pin_base` | text |  |  | the branch that the pin file is read from. It wins over base for the pin file and turns on no check of a candidate. |
| `at` | text |  |  | the head that a pr_fetch of this run returned. The gate tests that commit and reports it. Any other commit is refused, and so is a call with run and host. After a pr_fetch, a gate needs at. An empty text tests the item folder. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `passed`, `head`, `tree`, `report`, `steps`, `required`, `host_loss`, `host_losses`, `step`, `failure`.

Needs a repository, unless `run` is given.

### write

Run a program that changes a system outside the run, with a read-back and an undo, and return its result.

```starlark
write(run)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `run` | list | Yes |  | the program that changes a system outside the run, as a list of text. |
| `read_back` | list |  |  | a program that checks if the write is done. It exits with 0 when it is. |
| `undo` | list |  |  | a program that reverts the write if main fails. |
| `stdin` | text |  |  | the text that the program reads on its standard input. |
| `env` | dict |  |  | a dict of text that the program gets as environment variables. |
| `timeout` | text |  |  | a duration text that limits the program. |
| `name` | text |  |  | the suffix of the name of the step in the record. |
| `retries` | int |  | `0` | the number of new tries after a failed try, from 0 to 10. |
| `backoff` | text |  |  | the wait before the first retry, as a duration text. It needs retries. |

Returns: `stdout`, `stderr`, `rc`, `key`, `skipped`, `attempts`.

### sandbox

Make the sandbox value for the sandbox keyword of a command step.

```starlark
sandbox()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `network` | list |  |  | the list of hosts that the program may reach. |

### host_up

Launch the build host of the project when it is absent and return started and host. started is true only when this call launched the host. A project with a table of host sizes leaves the launch to the first gate, and the result then has started false and deferred true.

```starlark
host_up()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `host` | text |  |  | the name of a host that build_host of the project declares. The first one is the default. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `started`, `host`, `deferred`.

### host_teardown

Stop the build host that this chain launched and return down and reason.

```starlark
host_teardown()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `host` | text |  |  | the name of the host to stop. It is the host that host_up recorded when left out. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `down`, `reason`.

## Wait and talk

### wait

Ask the owner a question and return the answer, or timed_out true at the deadline.

```starlark
wait()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `question` | text |  |  | the question that the wait shows to the owner. |
| `timeout` | text |  |  | a duration text. The wait ends with timed_out true at the deadline. No value waits with no deadline. |
| `to` | list |  |  | the names of the people who answer. |
| `quorum` | int |  | `1` | the number of people in to who must answer. |
| `choices` | list |  |  | the closed set of texts that an answer may be. |
| `remind` | list |  |  | the shares of the timeout, each above 0 and below 1, at which the wait reminds the people. |
| `name` | text |  |  | the suffix of the name of the step in the record. |
| `schema` | any |  |  | a JSON Schema that each answer must fit. |
| `holds` | text |  |  | the id of the item that the wait puts on hold once it is open. It needs to, choices or schema. |
| `via` | int |  |  | the number of the pull request or issue whose comments answer the people in to. It needs to, and to needs it. |

Returns: `answer`, `answers`, `timed_out`, `verified`.

### sleep

Pause the run for the duration and return a struct with slept, the seconds that this run slept.

```starlark
sleep(duration)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `duration` | text | Yes |  | how long the run sleeps, as a duration text such as "90s". It is above zero. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `slept`.

### send

Put a message on the inbox of the parent run, of a run that spawn or round_pass returned, or of the open run of an item. Return the id of the message.

```starlark
send(to, topic, value)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `to` | any | Yes |  | the receiver: "parent", "item:&lt;id>" with the id of an item, or a run that spawn or round_pass returned. |
| `topic` | text | Yes |  | the topic of the message. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A topic that starts with "beehest." is reserved. |
| `value` | any | Yes |  | the value of the message. It must be JSON-safe and at most 65536 bytes as JSON. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `id`.

### recv

Wait for the next message of a topic on the inbox of the run. Return value, sender, id and timed_out, which is true at the deadline.

```starlark
recv(topic, timeout)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `topic` | text | Yes |  | the topic to wait on. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A topic that starts with "beehest." is reserved. |
| `timeout` | text | Yes |  | a duration text such as "10m". It is above zero. The wait ends with timed_out true at the deadline. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `value`, `sender`, `id`, `timed_out`.

### publish

Set the value of a key of this run and return None. A parent run reads the value with progress. A new value replaces the last one.

```starlark
publish(key, value)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `key` | text | Yes |  | the key to set. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A key that starts with "beehest." is reserved. |
| `value` | any | Yes |  | the value to publish. It must be JSON-safe and at most 65536 bytes as JSON. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

### progress

Read the value that each run that spawn or round_pass returned published under a key, and return a list of structs with item, run, set and value. The call does not wait.

```starlark
progress(runs, key)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `runs` | any | Yes |  | the runs that spawn or round_pass returned in this run. A run that neither call returned fails the call. |
| `key` | text | Yes |  | the key to read, as publish set it. It has 1 to 64 characters from a-z, 0-9, _, . and -, and starts with a letter or a digit. A key that starts with "beehest." is reserved. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

### stream

Return the entries of the agent stream of a run that spawn or round_pass returned after a cursor, in entries, with next and ended. The call waits up to the timeout for a new entry.

```starlark
stream(run, timeout)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `run` | any | Yes |  | a run that spawn or round_pass returned in this run. |
| `after` | text |  |  | the next of an earlier call. The empty text starts at the first entry. |
| `timeout` | text | Yes |  | a duration text such as "5s". It is above zero. The call waits at most this long for a new entry. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `entries`, `next`, `ended`.

## Run many

### spawn

Start the items as runs of the same workflow file and return runs, a list of structs with item and run. Each run calls the entry function with its item.

```starlark
spawn(items)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `items` | list | Yes |  | the ids of the items to start, as a list of text. Each item is in the list once, and the item of this run is not in it. |
| `entry` | text |  |  | the function of the workflow file that each run calls with its item. The call uses "main" when left out. |
| `base` | text |  |  | the branch at which the worktree of each run is cut. The call uses the base of the round item when left out. For a round item it must equal the base of the round. |
| `name` | text |  |  | the suffix of the name of the step in the record. |
| `retries` | int |  |  | the number of times that gather or first_of starts a run again after it fails, from 0 to 10. A run that was canceled by hand is not started again. The call uses 0 when left out. |
| `on_open` | text |  |  | what the call does with an item that has an open run. "join" fails the call, except that a resumed run goes on with an open run that it spawned itself. "replace" cancels the open run with its children and starts the next attempt. The call uses "join" when left out. |
| `again` | bool |  |  | with true, an item whose last run succeeded starts its next attempt, and with false the call reuses that run and starts nothing. Use true for an item that a queue read as ready. The call uses false when left out. |

Returns: `runs`.

### gather

Wait for the runs that spawn or round_pass returned and return results, one outcome for each run in call order. With fail "raise", the call fails after the first failed run.

```starlark
gather(runs)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `runs` | any | Yes |  | the result of spawn or round_pass, or a list of its runs. A run that neither call returned in this run fails the call. |
| `fail` | text |  |  | "return" gives every outcome to the workflow. "raise" cancels the open runs at the first failed run and then fails the call. The call uses "return" when left out. |
| `timeout` | text |  |  | a duration text above zero that limits the wait of the whole group. No value waits with no deadline. |
| `on_timeout` | text |  |  | "cancel" cancels the runs that are still open at the timeout. "return" leaves them open. It needs timeout, and the call uses "cancel" when left out. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `results`.

### first_of

Wait for the first of an ended run, a message on a listed topic, or the timeout. Return kind, run, outcome, runs and message.

```starlark
first_of()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `runs` | any |  |  | the result of spawn or round_pass, or a list of its runs. A run that neither call returned in this run fails the call. A run that an earlier first_of call returned does not win again. |
| `topics` | list |  |  | the topics of the messages to wait for. A message on one of them ends the call with kind "message". |
| `timeout` | text |  |  | a duration text above zero. The call returns kind "timer" at this time. No value waits with no deadline. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `kind`, `run`, `outcome`, `runs`, `message`.

### cancel

End one run that spawn or round_pass returned, with its children, and return a flag that is true when this call ended the run. A run that already ended stays as it is.

```starlark
cancel(run)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `run` | any | Yes |  | one run from the result of spawn, or one run that round_pass returned. A run that neither call returned in this run fails the call. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `cancelled`.

### run_read

Return the last run of each item in runs, in the order asked, and the number of free slots of the items queue in free.

```starlark
run_read(items)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `items` | list | Yes |  | the list of item ids to read. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `runs`, `free`.

### lease_take

Take a named lease of the project and hold it across the steps that follow, until lease_release or the end of the run. Return acquired, false when the lease stayed with another run for the whole timeout.

```starlark
lease_take(lease)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `lease` | text | Yes |  | the name of the lease. Two runs of one project that name the same lease never hold it at once. It holds letters, digits, dots, dashes and underscores. |
| `timeout` | text |  |  | how long the call waits for the lease, as a duration text such as "10m". It is above zero. The default is 30m. A call that waits this long returns acquired false. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `acquired`.

### lease_release

Free a lease that this run holds and return released. A lease that the run does not hold is refused.

```starlark
lease_release(lease)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `lease` | text | Yes |  | the name of the lease that this run holds. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `released`.

## Deliver

### push

Push a head of the clone of the project to a branch from the engine, and return head and branch. A branch that is at the head already is no error.

```starlark
push(branch, head)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `branch` | text | Yes |  | the name of the branch to push to. It is not empty. |
| `head` | text | Yes |  | the commit of the clone to push. It is not empty. |
| `expect` | text |  |  | the commit that the branch must hold now. The push then carries a lease on it. No value allows a new branch or a fast forward only. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `head`, `branch`.

Needs a repository.

### pr_open

Open the draft pull request of the item once and return number, created and stack. A pull request that is open on the branch of the item is not written again.

```starlark
pr_open(title, base)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `title` | text | Yes |  | the title of the pull request. It is not empty. |
| `base` | text | Yes |  | the base branch of the pull request. A parent that has an open pull request replaces it with the branch of the parent. |
| `body` | text |  |  | the body of the pull request, written as given. A pull request that is open keeps its body. |
| `parent` | text |  |  | the id of the item that this item depends on. When its pull request is open, the base is the branch of the parent, and the pull request links into the stack of the parent if the forge has native stacks. A parent that merged links nothing. A parent with no pull request fails the call. |
| `forbid_text` | list |  |  | the list of RE2 patterns that no line of the title or the body may match. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `number`, `created`, `stack`.

Needs a forge.

### pr_review

Post a review on the pull request of the item, or on pull request pr, at the head that the workflow read, and return number and error. The forge posts nothing when the pull request is not open or its head is not head.

```starlark
pr_review(head, event, text, key)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `head` | text | Yes |  | the full 40-character commit id that the review stands for. The forge posts nothing when the head of the pull request is another. |
| `event` | text | Yes |  | the kind of review: "approve", "request_changes" or "comment". |
| `text` | text | Yes |  | the text of the review. It is not empty. |
| `key` | text | Yes |  | the key that makes the call safe to repeat. The engine joins it to the id of the run, so the same key posts one review within one run. |
| `pr` | int |  |  | the number of the pull request. It is the pull request of the item when left out. |
| `failure` | text |  |  | "raise" ends the run when the post fails. "return" gives the cause in the field error. |
| `forbid_text` | list |  |  | the list of RE2 patterns that no line of the text may match. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `number`, `error`.

Needs a forge.

### merge

Merge the members of one union in landing order and return merged, rejected, deferred, rest, moved, reason and tip. With a gate that this run recorded, it merges only the union that the gate judged.

```starlark
merge(members, base, repo, name)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `members` | list | Yes |  | the members of the union in landing order, each as struct(item = ..., head = ...) with the required field closes, a list of issue numbers (closes = [] for none), and the optional fields kept, closing and own_draft. No item appears twice. |
| `base` | text | Yes |  | the base branch that the members merge into. |
| `repo` | text | Yes |  | the repository that holds the pull requests. |
| `gate` | any |  |  | the result of a gate call of this run on the union. The call fails when the value is no gate of this run, and when the gate gave no verdict. A gate with a failed step rejects every member and merges none. |
| `hold` | text |  |  | the label that holds a pull request. A member with this label is refused. |
| `own` | dict |  |  | a dict with logins and emails that name the own identity of the run, as {"logins": [...], "emails": [...]}. |
| `forbid_text` | list |  |  | the list of RE2 patterns that no line of the body or of a commit message may match. |
| `name` | text | Yes |  | the name of the call. It makes the step names unique, so each call of a run needs its own. |

Returns: `merged`, `rejected`, `deferred`, `rest`, `moved`, `reason`, `tip`.

Needs a forge.

### pr_checks

Read the checks and the commit statuses of the head of the pull request of the item, or of pull request pr, and return number, head, state, moved, total, passed, failed, pending, skipped, missing and checks. The state is "success", "failure" or "pending". A head whose checks are all skipped is pending, unless vars.allow_no_checks is true. The call reads once and never waits. A status that the engine posts has engine true and is not counted. A canceled run of another event than the pull request, such as the push of a tag, is listed and not counted when a pull_request run of the same check passed, or when the forge does not require it and the pull request has a run of its own. A canceled run whose job reached its time limit counts as failed, and so does a canceled run whose annotations cannot be read. A row is the engine's own only when it is a bare commit status with an engine name that the account of the writer role posted. A check run, which names a workflow or a link, never is, whatever its name, and a row with that name from another account counts like any check. Where the project has no writer role or the forge reports no poster, the name alone decides. An item with no pull request is an error.

```starlark
pr_checks()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `pr` | int |  |  | the number of the pull request. It is the pull request of the item when left out. |
| `require` | list |  |  | the names of the checks that must be present. A name that no check has, or whose checks are all skipped, leaves the state pending, and the result lists it in missing. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `number`, `head`, `state`, `moved`, `total`, `passed`, `failed`, `pending`, `skipped`, `missing`, `checks`.

Needs a forge.

### pr_feedback

Read the review threads and the reviews of the pull request of the item, or of pull request pr, and return found, number, threads, reviews, omitted and unresolved. The keywords select the threads.

```starlark
pr_feedback()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `pr` | int |  |  | the number of the pull request. It is the pull request of the item when left out. |
| `authors` | list |  |  | the logins whose threads the call keeps. A thread of a listed login stays when its state fits the state keyword, and a thread of any other login goes. |
| `bots` | bool |  |  | true keeps the threads that a bot started, and false drops them. It is true when left out. A list in authors replaces it. |
| `state` | text |  |  | the threads to keep: "unresolved", "resolved" or "all". The call keeps the unresolved threads by default. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `found`, `number`, `threads`, `reviews`, `omitted`, `unresolved`.

Needs a forge.

### pr_thread_resolve

Resolve one review thread of the pull request of the item, or of pull request pr, and return number, resolved, changed and error. A thread that is resolved already changes nothing.

```starlark
pr_thread_resolve(thread)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `thread` | text | Yes |  | the id of the thread, as pr_feedback gave it. It is not empty. |
| `pr` | int |  |  | the number of the pull request. It is the pull request of the item when left out. |
| `failure` | text |  |  | "raise" ends the run when the resolve fails. "return" gives the cause in the field error. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `number`, `resolved`, `changed`, `error`.

Needs a forge.

### pr_comment

Add a comment to the pull request of the item, or to pull request pr, and return number and error. The same key in the same run adds one comment.

```starlark
pr_comment(text, key)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `text` | text | Yes |  | the text of the comment. It is not empty. |
| `key` | text | Yes |  | the key that makes the call safe to repeat. The engine joins it to the id of the run, so the same key adds one comment within one run. |
| `pr` | int |  |  | the number of the pull request. It is the pull request of the item when left out. |
| `failure` | text |  |  | "raise" ends the run when the post fails. "return" gives the cause in the field error. |
| `forbid_text` | list |  |  | the list of RE2 patterns that no line of the text may match. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `number`, `error`.

Needs a forge.

### pr_edit

Replace the title, the body or both of the open pull request of the item, and return number, changed, title, body, old_title, old_body and error. A text that is the same on the forge writes nothing, and an expected text that the forge no longer has is refused. A pull request of another account is refused.

```starlark
pr_edit()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `title` | text |  |  | the new title of the open pull request of the item. An empty title leaves the title alone. |
| `body` | text |  |  | the new body of the open pull request of the item, written as given. An empty body leaves the body alone. |
| `expect_title` | text |  |  | the title that the workflow read. The call is refused when the title on the forge is neither this text nor the new title. It needs title. |
| `expect_body` | text |  |  | the body that the workflow read. The call is refused when the body on the forge is neither this text nor the new body. It needs body. A line ending of CRLF equals LF in the compare. |
| `failure` | text |  |  | "raise" ends the run when the edit fails. "return" gives the cause in the field error. |
| `forbid_text` | list |  |  | the list of RE2 patterns that no line of the title or the body may match. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `number`, `changed`, `title`, `body`, `old_title`, `old_body`, `error`.

Needs a forge.

### pr_read

Read the pull request of an item and return found, number, state, head, draft, labels, author, assignees, reviewers, links and unread. An item with no pull request gives found false.

```starlark
pr_read()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `id` | text |  |  | the id of the item whose pull request the call reads. It is the item of the run when left out. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `found`, `number`, `state`, `head`, `draft`, `labels`, `author`, `assignees`, `reviewers`, `links`, `unread`.

Needs a forge.

### pr_state

Read the state of pull request pr, open or not, and return state: OPEN, CLOSED or MERGED. A read that fails ends the run.

```starlark
pr_state(pr)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `pr` | int | Yes |  | the number of the pull request to read. It is 1 or more. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `state`.

Needs a forge.

### pr_fetch

Fetch the head of pull request pr from the remote of the project with the hooks off, and return head. The files of the item folder stay as they are. An agent call with edits = False and at = head reads the files of the pull request. A gate and a command with at = head test it. A fork head is read from refs/pull. A pull request that the remote lacks gives an error of the step. A run of an own item fetches only a pull request of the owner. A pull request of another account, or one whose author cannot be read, gives an error and is not fetched.

```starlark
pr_fetch(pr)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `pr` | int | Yes |  | the number of the pull request whose head the call fetches. It is 1 or more. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `head`.

Needs a forge.

### pr_list

Return the open pull requests of the project in pulls, in the order of the forge. Each one has number, branch, base, author, draft, title, labels, review_decision, foreign and cross_repository.

```starlark
pr_list()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `base` | text |  |  | the base branch of the pull requests. No value lists every open pull request. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `pulls`.

### pr_merged

Return the newest pull requests merged into a base in pulls, at most 500, each with number, base and the issues that it closes with a keyword in closing.

```starlark
pr_merged(base)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `base` | text | Yes |  | the base branch that the pull requests merged into. It is not empty. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `pulls`.

### pr_history

Return pulls, the pull requests of an item in every state, each with its number, title, state, branch, base, merged_at, closing_comment and foreign. A foreign pull request has no title, and no branch other than the branch of the item, and a closing comment from another account is empty, when the run may not hold foreign text. An item with no pull request gives an empty list.

```starlark
pr_history()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `item` | text |  |  | the item whose pull requests the call reads. It is the item of the run when left out. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `pulls`.

Needs a repository.

### remote_branch

Read the branch of an item on the remote and return branch, found, sha, held and unread. held is true when the next run of the item starts with the commits of the branch.

```starlark
remote_branch()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `id` | text |  |  | the id of the item whose branch the call reads. It is the item of the run when left out. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `branch`, `found`, `sha`, `held`, `unread`.

Needs a repository.

### pr_closing

Return the issues that merging a pull request closes, as found, issues, forge and error. The pull request is the one with number pr, or the pull request of the item.

```starlark
pr_closing()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `item` | text |  |  | the item whose pull request the call reads. It is the item of the run when both item and pr are left out. Do not pass it with pr. |
| `pr` | int |  |  | the number of the pull request to read. A failed read gives its cause in error. Do not pass it with item. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `found`, `issues`, `forge`, `error`.

Needs a repository.

### preflight

Read the pull request of the item and return ok, stop, code and reason. A stop is a result and no error. A stop that it finds also ends the item with that code.

```starlark
preflight()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `head` | text |  |  | the full 40-character commit id that the caller expects. A pull request with another head stops with head moved. An empty value checks nothing, and a value of another length is refused. |
| `base` | text |  |  | the base branch that the caller gated against. A pull request that targets another branch stops with base changed. An empty value checks nothing. |
| `id` | text |  |  | the id of the item whose pull request the call reads. It is the item of the run when left out. |
| `name` | text |  |  | the suffix of the name of the step in the record. |
| `stacked_on` | text |  |  | the branch of the open parent of a stacked pull request. A pull request that targets it passes the check of base too, because the forge moves the pull request to base when the parent merges. The call reads it only with base. |

Returns: `ok`, `stop`, `code`, `reason`.

Needs a forge.

### push_tag

Push a lightweight tag at a head of the clone of the project from the engine, and return tag and head. The push never moves a tag: a tag that is at the head already is no error, and a tag at another commit stops the step.

```starlark
push_tag(tag, head)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `tag` | text | Yes |  | the name of the tag to push, with no refs/tags/ prefix. It is not empty. Git refuses a name that is not valid. |
| `head` | text | Yes |  | the full 40-character commit id of the clone that the tag names, in lower-case hexadecimal. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `tag`, `head`.

Needs a repository.

### base_tip

Fetch the base branch and return commit, tree and refused: the tip commit of the base on the forge, its tree, and the members that a run of an own item may not build, each with item and reason. A tip with no commit ends the step.

```starlark
base_tip(base, members)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `base` | text | Yes |  | the name of the base branch to read. |
| `members` | list | Yes |  | the item ids of the pull requests that the run folds onto the tip, or an empty list when it folds none. A call with no members is refused. A member whose pull request another account wrote, that has no pull request, or whose author cannot be read is refused. A run pinned to a build host with credentials = "none" refuses none. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `commit`, `refused`, `tree`.

Needs a forge.

## Items and issues

### item_read

Return the fields, the comments and the parent of the item of the run, or of its parent. The result has found, id, fields, comments, parent and foreign.

```starlark
item_read()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `of` | text |  |  | "self" reads the item of the run, and "parent" reads its parent. The default is "self". |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `found`, `id`, `fields`, `comments`, `parent`, `foreign`.

### item_list

Return the open items of the project in items, in the order of the tracker. Each item has id, severity, hold, parent, assignee, held_by, title, labels and foreign. held_by is the assignees that are not the account of the tracker.

```starlark
item_list()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `label` | text |  |  | the label that an item must carry. No value lists every open item. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `items`.

### item_create

File an item in the tracker and return its id, created and error. In one run, a repeat call with the same key returns the same item with created false. With shared true, the key counts across runs.

```starlark
item_create(title, key)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `title` | text | Yes |  | the title of the item. It is not empty. |
| `key` | text | Yes |  | the key that makes the call safe to repeat. The engine joins it to the id of the run unless shared is true. It is not empty. |
| `body` | text |  |  | the body text of the item. |
| `parent` | text |  |  | the id of the parent item. |
| `assignee` | text |  |  | the login of the person that the item goes to. |
| `severity` | text |  |  | the severity label, one of P0, P1, P2 and P3. No value files the item with no severity. |
| `operator` | bool |  |  | true marks the item as one that only the operator resolves. A tracker with no labels refuses it. |
| `failure` | text |  |  | "raise" ends the run when the tracker or forbid_text refuses the item. "return" gives the cause in the field error. |
| `forbid_text` | list |  |  | a list of RE2 patterns. The call refuses the text and files no item when one matches a line of the title or of the body. |
| `shared` | bool |  |  | true uses the key as it is, so every run of this engine that gives the same key gets the same item. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `id`, `created`, `error`.

### item_comment

Add a comment to an item of the tracker and return the id of the item. In one run, a call with the same key on the same item adds one comment.

```starlark
item_comment(id, text, key)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `id` | text | Yes |  | the id of the item to comment on. It is not empty. |
| `text` | text | Yes |  | the text of the comment. It is not empty. |
| `key` | text | Yes |  | the key that makes the call safe to repeat. The engine joins it to the id of the run. It is not empty. |
| `forbid_text` | list |  |  | a list of RE2 patterns. The call fails before it posts when one matches a line of the text. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `id`.

### item_status

Set the status of an item to open, closed or hold, and return its id and status. A call with the status that the item has changes nothing.

```starlark
item_status(id, status)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `id` | text | Yes |  | the id of the item. It is not empty. |
| `status` | text | Yes |  | the new status: "open", "closed" or "hold". |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `id`, `status`.

### item_stop

Record a stop of an item with a step, an exit code and a reason, and return recorded. The run goes on after the call. A stop of the item of the run shows in the result of the run. A stop of another item changes nothing in the result, and recorded is false.

```starlark
item_stop(step, code, reason)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `step` | text | Yes |  | the name of the step that shows as the stop in the result of the run. It is not empty. |
| `code` | int | Yes |  | the exit code of the stop, 1 or more. |
| `reason` | text | Yes |  | the text that shows as the reason of the stop. It is not empty. |
| `id` | text |  |  | the id of the item to stop. The item of the run is the default. A stop of another item changes nothing in the result of the run. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `recorded`.

### issue_state

Read the state of an issue and return state, found and error. State is OPEN or CLOSED. A read that fails gives found false and the cause in error.

```starlark
issue_state(number)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `number` | int | Yes |  | the number of the issue. It is 1 or more. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `state`, `found`, `error`.

Needs a repository.

### issue_edit

Add labels, remove labels and set the milestone of an issue or a pull request by its forge number, or of the open pull request of the item, and return number, changed, labels, milestone, added, removed, old_milestone and error. A label or a milestone that is set already writes nothing. A label or a milestone that the repository lacks is refused, and no label is made.

```starlark
issue_edit()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `number` | int |  |  | the number of the issue or the pull request in the repository of the project. It is the open pull request of the item when left out. |
| `add` | list |  |  | the list of label names to put on. A label that is on already writes nothing. A name is compared without case. A name that the repository has no label of is refused. |
| `remove` | list |  |  | the list of label names to take off. A label that is not on writes nothing. A name is compared without case. A label may not be in add and in remove. |
| `milestone` | text |  |  | the title of the milestone to set, open or closed. A title that no milestone of the repository has is refused. An empty title leaves the milestone alone. |
| `copy_from` | int |  |  | the number of an issue or a pull request in the repository of the project. Its labels are added and its milestone is set, unless milestone is given. No label is removed. |
| `failure` | text |  |  | "raise" ends the run when the edit fails. "return" gives the cause in the field error. |
| `forbid_text` | list |  |  | the list of RE2 patterns that no label to add and no milestone title may match. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `number`, `changed`, `labels`, `milestone`, `added`, `removed`, `old_milestone`, `error`.

Needs a forge.

### issue_assignees

Return assignees, the logins that hold an issue. An issue that nobody holds gives an empty list, and a read that fails ends the run.

```starlark
issue_assignees(number)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `repo` | text |  |  | the repository that holds the issue. It is the repository of the project when left out. |
| `number` | int | Yes |  | the number of the issue. It is 1 or more. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `assignees`.

Needs a forge.

### keep_issues

Return the issues of an owner line in the form keep #N, each as #N or owner/repo#N.

```starlark
keep_issues(text)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `text` | text | Yes |  | the owner line that keeps issues, as keep #N. |

### closing_references

Return the issues that the text closes with a closing keyword, each as #N or owner/repo#N.

```starlark
closing_references(text)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `text` | text | Yes |  | the text to read for closing keywords. |

## Rounds (can change in any release)

### round_pass

Read the pass of this run and the open runs of its round. Return round, number, id, held, seen, acked, posted and runs. It runs only in a round item. For a project with a writer entry in credentials, the first pass fails on a base branch that does not require a pull request and the statuses beehest/gate and beehest/review. The first pass also fails on a base branch that does not accept a merge commit. It serves rounds and can change in any release.

```starlark
round_pass()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `round`, `number`, `id`, `held`, `seen`, `acked`, `posted`, `runs`.

### next_pass

Queue the next pass of the round with the loop state that it carries, and return its id. The pass starts when this run ends with no error. Call it once in a run. It serves rounds and can change in any release.

```starlark
next_pass()
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `held` | text |  |  | the text of the item that the loop holds. It reaches the next pass in the held field of round_pass. |
| `seen` | int |  |  | a whole number that reaches the next pass in the seen field of round_pass. |
| `acked` | int |  |  | a whole number that reaches the next pass in the acked field of round_pass. |
| `posted` | list |  |  | a list of text that reaches the next pass in the posted field of round_pass. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `id`.

### round_cut

Cut the next round branch at the trunk tip and move the open pull requests of the old branch to it. Return lines, and a refusal ends the item. It serves rounds and can change in any release.

```starlark
round_cut(old, new, pr, trunk)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `old` | text | Yes |  | the name of the old round branch. The open pull requests that target it move to the new branch. |
| `new` | text | Yes |  | the name of the new round branch, such as round-ii. The text after its last dash is the number of the round and is not empty. |
| `pr` | int | Yes |  | the number of the integration pull request of the old round. It is above 0, and the cut is refused until it is merged. |
| `trunk` | text | Yes |  | the name of the trunk branch. The new round branch starts at its tip. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `lines`.

Needs a forge.

### round_sync

Merge the trunk into a sync branch of the round branch and open a draft sync pull request. Return state, branch, source, number, head, base_tip and reason. It serves rounds and can change in any release.

```starlark
round_sync(base, trunk)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `base` | text | Yes |  | the name of the round branch. |
| `trunk` | text | Yes |  | the name of the trunk branch. The call writes nothing when the trunk has no commit that base lacks. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `state`, `branch`, `source`, `number`, `head`, `base_tip`, `reason`.

Needs a forge.

### round_land

Merge the sync pull request of a round, pinned to the gated head and the base tip that round_sync recorded. Return state, branch, source, number, head, base_tip and reason. It serves rounds and can change in any release.

```starlark
round_land(pr, head, base_tip)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `pr` | int | Yes |  | the number of the sync pull request, above 0. |
| `head` | text | Yes |  | the commit id that the gate ran on. The landing merges only this head. |
| `base_tip` | text | Yes |  | the tip of the round branch that round_sync recorded. The landing is stale if the branch moved. |
| `gate` | any |  |  | the result of an earlier gate call that passed on head. The landing then posts the gate status on that head. No value posts none. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `state`, `branch`, `source`, `number`, `head`, `base_tip`, `reason`.

Needs a forge.

### integration_pull

Find or open the integration pull request of a round, and write its body from the pull requests merged into the round branch. Return number, state and error. It serves rounds and can change in any release.

```starlark
integration_pull(base, into)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `base` | text | Yes |  | the name of the round branch. |
| `into` | text | Yes |  | the name of the trunk branch that the integration pull request targets. |
| `pr` | int |  |  | the number of the integration pull request. No value finds it, and a round item uses the number that its round recorded. |
| `title` | text |  |  | the title text, where {count} stands for the number of item pull requests merged into the round branch. No value leaves the title as it is. |
| `failure` | text |  |  | "raise" stops the item when the forge refuses a write. "return" gives the cause in the field error. |
| `forbid_text` | list |  |  | the list of RE2 patterns that no title in the body may match. A title that matches is left out. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `number`, `state`, `error`.

Needs a forge.

### pr_take

Post a notice on a pull request of another person, or take it after the grace period. Return code, lines and pr, and a refusal ends the item. It serves rounds and can change in any release.

```starlark
pr_take(pr, me, idle, grace, step)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `pr` | int | Yes |  | the number of the pull request, above 0. |
| `me` | text | Yes |  | the login that takes the pull request. The take adds it as assignee. |
| `idle` | text | Yes |  | the hours with no activity after which the pull request counts as idle, as text such as "24". |
| `grace` | text | Yes |  | the hours to wait after the notice before a take, as text such as "24". |
| `step` | text | Yes |  | "apply" posts the notice once. "take" takes the pull request when the rules and the grace period allow it. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `code`, `lines`, `pr`.

Needs a forge.

### ci_sweep

Cancel or rerun the Actions runs of a branch for a project that sets vars.ci_once, and return two lists, the ids of the runs that it canceled and the ids of the runs that it reran, and error, the failed read or write of the forge that ended the call early or the empty text. A lane branch has each run that is queued or in progress canceled. An integration branch has the runs of other commits canceled, and the runs of the tip canceled until gate_green is true. When gate_green is true, the newest canceled run of each workflow at the tip is rerun once. Only a run that a push or a pull request of this repository started is touched. A run of the commit that the branch is at now is not canceled because tip is old. The trunk is refused for every kind. A repository with no active workflow is left as it is. A forge that has no runs ability gives an error of the step. It serves rounds and can change in any release.

```starlark
ci_sweep(branch, kind)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `branch` | text | Yes |  | the name of the branch whose Actions runs the call reads. It is not empty. |
| `kind` | text | Yes |  | the kind of the branch: "lane", "integration" or "trunk". |
| `tip` | text |  |  | the full 40-character commit id at the tip of the branch. An integration branch needs it. |
| `gate_green` | bool |  |  | true when the host gate at the tip is green. It is false when left out. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `cancelled`, `rerun`, `error`.

Needs a repository.

### hand_off

Run the guards of merge on each pull request, mark it ready for the owner and watch it until each one is merged, closed, held back or moved. Return merged, rejected, deferred, tip, tree, gates, findings, note, unproven, moved, host_loss and host_losses. Only merged, rejected, deferred, note and moved hold data. It lands nothing itself. It serves rounds and can change in any release.

```starlark
hand_off(prs, base, repo, own, name)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `prs` | list | Yes |  | the pull requests to hand over, each as struct(item = ..., head = ..., closes = [...]). The list is not empty, and each member needs closes. |
| `base` | text | Yes |  | the base branch of the pull requests. |
| `repo` | text | Yes |  | the repository that holds the pull requests. |
| `own` | dict | Yes |  | a dict with logins and emails that name the own identity of the run, as {"logins": [...], "emails": [...]}. A commit of a pull request of ours with another address is refused. |
| `hold` | text |  |  | the label that holds a pull request. A member with this label is refused. |
| `forbid_text` | list |  |  | the list of RE2 patterns that no line of the body or of a commit message may match. |
| `name` | text | Yes |  | the name of the call. It makes the step names unique, so each call of a run needs its own. |

Returns: `merged`, `rejected`, `deferred`, `tip`, `tree`, `gates`, `findings`, `note`, `unproven`, `moved`, `host_loss`, `host_losses`.

Needs a forge.

### landing_proof

Check on the forge that each landed member is on the base, and return unproven, the members that the forge cannot show there, each with item and reason. It serves rounds and can change in any release.

```starlark
landing_proof(base, start, end, landed)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `base` | text | Yes |  | the base branch that the members landed on. |
| `start` | any | Yes |  | the tip of the base before the landing, as a struct with commit and tree, such as the result of base_tip. |
| `end` | any | Yes |  | the tip of the base after the landing, as a struct with commit and tree. |
| `landed` | list | Yes |  | the members that landed, each as struct(item = ..., head = ...). An empty list reads nothing. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `unproven`.

Needs a forge.

## Read the run and match text

### facts

Return the facts of the project of the run as a struct.

```starlark
facts()
```

Returns: `repo`, `source`, `forge`, `tracker`, `base_branch`, `gate`, `gate_steps`, `build_host`, `vars`, `runners`.

### env

Read a variable of the engine environment. The value is recorded, so a replay sees the first value.

```starlark
env(name)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `name` | text | Yes |  | the name of the environment variable to read. |
| `default` | text |  |  | the text to return when the variable is not set. |

### now

Return the time as RFC 3339 text in UTC, with whole seconds. A dry run has a clock of its own, which starts on 2030-01-02.

```starlark
now()
```

### earlier_calls

Return the number of calls of the named step that the earlier runs of the item made.

```starlark
earlier_calls(call)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `call` | text | Yes |  | the name of the call to count. |
| `name` | text |  |  | the suffix of the name of the step in the record. |

Returns: `count`.

### earlier_reads

Return the recorded results of the earlier steps of one kind and name, newest first.

```starlark
earlier_reads(kind, name)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `kind` | text | Yes |  | the kind of step to read, pr_closing or wait. A read of wait also has the title and the body of the item that its run read. |
| `name` | text | Yes |  | the name of the steps to read. |
| `item` | text |  |  | the item whose runs are read. It is the item of the run when left out. |
| `own_run` | bool |  | `False` | true when the steps of the calling run come first. |

Returns: `reads`.

### patched

Mark the first step of a changed workflow file, so an open run keeps its old path.

```starlark
patched(name)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `name` | text | Yes |  | the name of the patch, such as "plan-first". |

### struct

Make a struct from any keywords.

```starlark
struct(...)
```

### paths_outside

Return the sorted paths that no glob of allow matches.

```starlark
paths_outside(allow, paths)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `allow` | list | Yes |  | the list of globs that the paths may match. |
| `paths` | list | Yes |  | the list of paths to compare with allow. |

### forbidden_patterns

Return the positions of the forbid_text patterns that a line of the text matches, counted from 1.

```starlark
forbidden_patterns(text, forbid_text)
```

| Argument | Type | Required | Default | What it is |
|---|---|---|---|---|
| `text` | text | Yes |  | the text to test, line by line. |
| `forbid_text` | list | Yes |  | the list of RE2 patterns to test the text with. |
<!-- blocks:end -->

## How blocks combine

A workflow is ordinary Starlark. A `for` loop repeats blocks, such as three rounds of test and review. A function gives a set of blocks one name. A `load` statement shares that function between workflow files.

The files under `@beehest//` hold ready-made functions that you can load. See [workflow files](design/workflow-files.md).
