# The durable loop

Part of the [beehest architecture](../architecture.md).

`flow` runs each item as a DBOS workflow, and each agent step as a child workflow. For a first read, start at the diagram in [One item, end to end](#one-item-end-to-end).

## The durable loop

DBOS stores the state of every workflow in SQLite (`dbos.db`) in the state folder. If `BEEHEST_DATABASE_URL` holds a Postgres address, DBOS stores it in the schema `dbos` of that database instead, and the state folder holds no `dbos.db`. A finished step never runs again, so a crash resumes at the last finished step. The workflows make no outgoing request other than the model call.

### The inbox of a run

The messages to a run are not in the store of DBOS. The package `internal/inbox` owns `<state folder>/inbox.db`, a SQLite file with mode 0600. If `BEEHEST_DATABASE_URL` holds a Postgres address, the messages are in the table `messages` of the schema `beehest` and the package makes no file.

**Why beehest owns it.** A rewind of DBOS deletes the unread messages of the run, and `beehest resume` is a rewind. A rewind never touches the store of beehest.

**A take.** `recv`, `wait` and `first_of` take a message in one recorded step, `inbox:take`. The step reads the inbox, sleeps until a wake or the end of the wait, and reads again. Its record holds the number of the message, and that record is the only mark that the message is taken. A cancel or a crash during the step records nothing, so the message stays unread. A rewind that drops the step gives the message back.

**A wake.** Each engine has one follower that wakes its waits, so an idle wait reads nothing. The way is the one of DBOS (`dbos/internal/sysdb/notifier.go`).

- A wait subscribes in memory before its first read, so a message that comes after that read wakes it.
- A send of the same process wakes the wait after the commit.
- On Postgres a trigger tells the run and the topic of each new message with `NOTIFY`. The engine has one connection that listens, outside the pool. When a lost connection comes back, every wait wakes once.
- On SQLite the follower asks the store once a second for the messages above the last number that it saw, with one read for all waits.
- The follower also wakes each wait whose time is over on the clock, because a timer stands still while the machine sleeps.
- A wait on the clock alone, such as `sleep`, the wait for a login limit and the wait between two tries, records its end and waits in parts of one poll. It reads the clock after each part and reads no store.

A wake only says that a read can find something. A lost wake costs time and no message: once a minute the follower reads the messages of all open waits with one query, and wakes the waits that have one they did not take. DBOS makes this read once a minute for each wait. With 1000 open waits on Postgres that cost about half as much processor time again as the rest of the engine.

**The order.** Each message gets a higher number than the messages in the store. A run takes the message with the lowest number that no recorded step of it holds. On Postgres a message can commit after one with a higher number, so the run compares each number with the ones that it took, and not with the highest.

**A send.** `send` stores the message inside its own recorded step. The key of the message holds the id of the send, the time that the store made the sending run, and a hash of the value. A crash after the insert runs the step again, and the second insert stores nothing. If the store gives an error, such as a lost connection or a lock that is held too long, the step tries again up to 14 times, with waits that last five minutes in all. On Postgres each try first reads the sending run through DBOS, and that read waits for a server that is away. So an outage of the server uses up no try, and the send goes on when the server is back. A refusal because the receiver ended is not tried again, and a cancel ends the wait.

**A command that sends.** `beehest send`, `beehest answer` and `beehest say` give up after two minutes with no answer from the database, and say what to check. If the server is silent, the end can take about 15 seconds more. If no write began, the error says to run the command again. A write that began can have stored the message, so the error then gives the key: the same command with that `--key` directly after its name stores no second message. A flag after `-- <text>` is a part of the text. Ctrl-C ends the command. If the server is silent, this takes up to about 15 seconds.

**The end of a message.** A message stays in the store until its run is deleted. The retention deletes the messages of a run before the run. Each start of an engine also deletes the messages of runs that are gone, also when the engine keeps all runs. A client that starts a new run first deletes the messages that an earlier run with the same id left. So a new run that gets an old id reads no old message, with one exception: a delete of the engine that fails only warns, and the old messages stay.

### Item and phase workflows

#### The item workflow ID

An item workflow has the ID `item-<n>-r<k>`, where `k` counts the attempts at the item. Because of this ID, a second start of the same attempt joins the first.

A start can ask to replace the open run in place of joining it: `beehest run <item> --on-open replace`, the `RunOnOpen` option of the library, or `on_open="replace"` in a `spawn` call. The default is `join`. A start that names the run that it waits for replaces nothing: it joins that run and cancels no run. A `spawn` call with `join` refuses an item that has an open run. One run is an exception: a run that the spawning run started, and that no earlier `spawn` call of this execution returned. It is open because a resume goes back to an early step and plans the later calls again. The call returns that run, and it goes on. A run that another build stored is no such exception, because no engine of this build starts it. `beehest run` names a run in this way for an item with rounds that has an open pass. A replace takes `probe.lock`, reads the newest run of the item again, and cancels it with its children, as `beehest cancel` does. A canceled run is terminal, so the existing attempt rule then starts attempt `k+1`: a replace adds no second way to number attempts. The read goes through the store view, so a run under a move reads as open. The lock makes the replace wait for the mover, and then it cancels the rewound run. A run that ended since the first read is not canceled. For `beehest run` and the library, the replace holds `probe.lock` until attempt `k+1` is open, so a reader that holds the lock never sees the item with no open run. The cancel of a `spawn` call is one recorded step, and the child starts after it: a start of that item in between plans the same attempt id, and the store keeps one run. A failed run and an open run of another project are refused as for a start with no option, before any cancel. The option is an instruction of the start: the store never holds it, so a resume and a replay read it empty. Each claim has its own owner token, so the release of attempt `k` frees only its own claim. A running engine releases the claim of `k` at its next tick, after the function of `k` returns, and the cancel mark of `k` stays until then. The claim step of `k+1` waits until no other run of its item has a cancel mark, for at most the release time of the clock. A run that replays its claim step, as a resumed or forked run does, makes no take and does not wait. If the mark stays longer, because the engine stopped, the claim ends with its refusal, which names the holder. The release of `k` removes the worktree of the item only when no newer run of the item exists, because attempt `k+1` uses the same worktree. A `spawn` call that replaces an item that a run above it executes is refused, because the cancel would stop the run that spawns it. When a `beehest run` that joined an engine replaces the run and then takes over after the engine stops, the takeover joins the new run and cancels nothing.

#### A start can wait for later starts

A start can hold itself back for a window: `beehest run <item> --debounce 30s` or the `RunDebounce` option of the library. A later start of the item in the window takes the place of the earlier start. One run starts when the window ends, with the input of the last start, and it keeps the ID `item-<n>-r<k>` of the first start. A start after the window makes a new run. The default is no window.

The DBOS `Debouncer` owns the window. The item is the key, and the run is a delayed run on the `roots` queue, so it survives a crash of the engine and a second process can bounce it. A bounce moves the delay and replaces the stored input of the delayed run, and the store never holds the option itself. A hold ends 10 windows after the first start, so a stream of starts cannot keep a run from starting for ever. DBOS fixes this cap when it stores the first start, so a later start with a longer window does not move it. If the window ends between the check of the start and the call to DBOS, the call finds the key free and answers with the run that now exists, so the input of that start is dropped and the start joins the run, as a start after the window does. A debounced start has no priority, because DBOS refuses one. `spawn` has no debounce: `beehest check workflow` says it is an option of `beehest run`.

With a window, an open run that has started is joined, as with no window. With `--on-open replace`, the first start cancels the open run at once and enqueues the delayed run. Later starts bounce that delayed run and never cancel it. An open pass is the exception: the start names the pass, joins it and cancels nothing. A start for another project than the delayed run is refused, with or without `replace`. A delayed run has not started, so it never moves to another build: a debounced start from a build with another version is refused, and the delayed run keeps its input and its version. Run `beehest cancel <item>` of the build that stored it to end it.

#### Who runs the item workflow

The engine that `beehest run` starts runs the item workflow at once, outside any queue. With a debounce window, the engine enqueues the run on the `roots` queue as a delayed run, and the same engine dequeues it when the window ends.

When an engine already holds the state folder (`beehest serve` or another `beehest run`), `beehest run` joins it:

- It enqueues the item workflow on the queue `items` with the same ID.
- The limit of [the items queues](#the-places-of-the-items-queues) applies, so a full queue delays the run.
- The join refuses a build that differs from the version the live engine wrote into the file `engine.version` of the state folder.
- The joined run gets the default place, because the client sets no severity.
- Progress lines print in the log of the engine, not in the terminal of the joiner.
- If the engine stops before the run ends, the run stays open in the store. After the grace time of 10 seconds, the joined `beehest run` starts its own engine for the item, and the launch of that engine recovers the run. When two joined commands do this at once, one takes the state folder and the other joins it. The command keeps the id of the run that it waits for, and each later start of the command names that id. Such a start joins that run, open or ended, and never plans an attempt. A run that the other engine ends first gives its result, its failure or its cancel, and does not run again. A `beehest run` that finds an open run of its item at its start keeps the id in the same way. The id is an instruction of the start, so the store never holds it.

#### The steps of the item workflow

The workflow runs these steps in order:

1. Read who wrote the item, in the step `origin`. A foreign item that the run may not hold ends the run here, with no claim (see [trust](trust.md)).
2. Claim the item (see "The key of the claim").
3. For a round item, make its worktree in a recorded step that stores the commit of the worktree (see "The folder of a program" in the workflow files). A resume replays the step, so the run keeps the commit that it started on, and a later step makes a removed worktree again at that commit. Any other item gets its worktree from its first `agent` call. The phase of each `agent` call also makes a removed worktree again before its agent starts, from the branch of the item or at the stored commit of a round item.
4. Run `main(item)` of the workflow file on one Starlark thread. Each builtin call runs as a recorded step, so a restart replays `main` and skips the steps that finished. Then run `finish(item)` if the file defines it, unless the run was canceled.
5. Release the worktree, then release the claim.

#### The login of the run

An `agent` step that names no `runner` uses the login of the run.

- A run that a spawn or the queue started has its login in its input.
- A run that `beehest run` started picks the login at its first such step, from the pool (see [Runner pool](runtime-checks.md#runner-pool)). The step waits when the usage caps leave no room. The log and `beehest status` say why: see "The wait for a usage limit" in [Runner pool](runtime-checks.md#runner-pool).
- A run with no such step picks no login.

The pick is a recorded step, so a resume keeps that login. A step that resumes a session runs on the login that owns the session. An empty pick fails the step.

#### The `gate` step

The `gate` step runs the gate of the project and reports `passed`, `head`, `tree`, `report` and `steps`.

- `steps` lists each step of the gate with its `name` and its `status` (`pass`, `fail` or `unknown`).
- `tree` is the tree id of `head`, read from the worktree before the gate runs.
- `beehest status` names the result of each step of the newest gate of a run, also for a green gate. For a step with a JUnit report, it gives the number of tests that ran and that were skipped. A step with no report gets no number. A build host counts a report as this machine does, or gives no number, as for a report that was cut. For a gate on a build host, it also names the host and the path of the log there. A workflow reads none of these counts, hosts or paths.
- A gate that runs a program records an empty `tree`. A resumed host job also records an empty `tree`, unless the resumed head equals the current head.

#### The `follow_ups` argument of the review loop

The `agent` step has no follow-ups setting. The review loop of the remediation example (`review_fix`) takes `follow_ups = "allow"` (the default) or `"forbid"`.

With `"forbid"`, the loop adds the output `open` to each review call. The agent writes `open` as a text with one line for each open finding, and an empty text for none. A review with a non-empty `open` and a verdict that is not `reject` gets the verdict `changes` in the loop. With `"allow"`, the verdict of the agent stands.

A workflow that calls `agent` itself reads the output `open` in the same way. The remediation example sets `"forbid"`.

#### The ledger of the review loop

A review has no per-finding value, so a finding gets new words in each fix round and a workflow cannot tell a fixed finding from a new one. The review loop keeps a ledger of the findings of the run. The ledger is a value of the run. A new run of the item starts with an empty ledger. The loop has no argument that turns it off.

- Each review writes the output `findings`: a JSON list of objects with the text keys `id`, `severity`, `path` and `text`. The reviewer reads the ledger in its data file and reuses the `id` of an earlier finding, also when the line moved, the words changed or the file was renamed. The `id` of a new finding is empty, and the loop gives it `f-<n>`.
- Each fix writes the outputs `resolved`, a JSON list of ids, and `wontfix`, a JSON list of objects with the keys `id` and `reason`.
- The data file of a review holds the key `ledger` with every entry, whatever its state. The data file of a fix holds the open entries. The data dict of the caller stays in the file beside the key `ledger`.
- The result field `ledger` lists the entries with `id`, `path`, `severity`, `text`, `state` (`open`, `fixed`, `wontfix` or `older`), `reason`, `raised_in` and `last_raised`. The last two are the numbers of review calls, and the first review call is 1.

The reviews decide the state of an entry. A listed id goes to `open` and takes the new `path`, `severity` and `text`, also when it was `fixed` or `wontfix`. An `open` entry that a review omits goes to `fixed`. A `wontfix` entry that a review omits stays `wontfix`. A `wontfix` of a fix sets the state and the reason, and the reason stays when a review lists the id again. A `resolved` id is only checked against the ledger. It moves no state, and the next review decides.

With `gate_when_ready`, a listed finding with the severity `pre-existing` goes to `older` in place of `open`. It is a fault that the base has too, that the change does not make worse, and that the change does not need to be correct. An `older` entry stays `older` when a review omits it, and it goes to `open` when a review lists it with another severity. No fix gets it as work, and a `wontfix` of a fix does not move it. A review whose findings are all `pre-existing` has the verdict `approve`. With `follow_ups = "forbid"` this holds only when the output `open` of the review is empty: a reviewer leaves an older fault out of `open`, so any text there is a finding of the change.

The example files each `older` entry after the loop as an issue with the severity P2 (step `older-<id>`) and names the issues in one comment on the draft (step `older-faults`). The title and the body pass `forbid_text`, as each other text of the example does. An issue that the check or the tracker refuses does not stop the run: the entry stays in the ledger, and the comment names its id for the owner and holds no text of it. A foreign item files no issue and gets a fixed sentence with the count. A new run of the item starts with an empty ledger, so it can file the same fault again. A run that fails inside the loop files none.

The approval comment of the example lists the `wontfix` findings with the reasons. If a finding or its reason matches a pattern of `forbid_text`, the comment shows its id and the position of the pattern, and the text stays in the run record.

Each review, fix and design step checks the form of its outputs as a part of the step, with `output_check`. A wrong form is a refused output file, so the second try of the step corrects it in the same session, with the reason. The loop stops the item with a refusal that names the bad value when `review_outputs` or `fix_outputs` names an output that the ledger writes, or the `data` dict of the caller has the key `ledger`. It also stops the item when no try is left and one of these still holds:

- `findings`, `resolved` or `wontfix` is not a JSON list, or an entry of it has no text for a key.
- an id is not in the ledger, or a review lists an id twice.
- a `wontfix` has an empty reason.
- the `decision` of the design step is not one that it can take.

The loop cannot see the meaning of a finding. A reviewer that reuses an id for another finding hides the first one. The design agent gets no ledger.
- A literal `"forbid"` or `"audit"` whose literal `outputs` lack `verdict`.

The check sees only calls named `agent`. A call through an alias or a wrapper is checked when the run starts it.

#### The `pin` keyword and the `merge` step

An `agent` step with a `pin` starts only when the head of the worktree equals the pin, so a review reads the head that the gate passed.

The `merge` step reads the forge, marks the pull request ready at the pinned head, and watches it until it merges. A change request or a conflict sets the pull request to draft and ends the item.

#### The phase workflow

Each agent step runs as a child workflow named `phase`. The phase starts the agent with the prompt text of the step.

- The agent is a subprocess (`claude -p`) in its own process group.
- The step sets a total timeout and an idle timeout.
- A phase that does not exit with code 0 stops the item with an error that names the step.

### Queue and limits

#### The queues

The queue holds only phases. Phases run on the queue `agent-steps`, or on the queue `reviews` for an agent call with `edits = False`.

- The partition key of a phase is the login. Each partition of a queue runs at most `agents.per_login` phases at once. The default is 1.
- Each queue has a limit over all logins: `agents.max_concurrent` for `agent-steps` and `agents.max_review_concurrent` for `reviews`.
- With `agents.concurrency = "adaptive"`, `agents.max_concurrent` is the ceiling of the queue `agent-steps`, and the limit moves at run time between `agents.per_login` and that ceiling. One controller in the engine writes the limit to the queue row once each minute. It adds one when every login has room under its usage caps and a phase waits. It halves the limit, never below `agents.per_login`, when a phase ends at a provider limit, and it adds nothing until the reset time of that limit. A lower limit stops no running phase and starts no new one. `beehest status` shows the limit.
- The versions up to v0.1.0-alpha.13 use a queue with the name `agents` in place of `agent-steps`. This version never writes that queue, so such a version can start again on the same store with its own limits.
- A canceled phase keeps its slot while its agent stops. After 30 seconds the terminal of the engine names the agent that still runs. The same limits hold from the moment that the runner stops an agent by itself, at a time limit or at a cap. If the agent still runs after five minutes, the phase ends and gives its slot back to the queue, but the engine still counts the agent for the limit of its login and for the limit over all logins. So, while the engine runs, no login runs more agents than its limit. A step waits for a slot before it looks at the caps. If such agents fill the limit of its login, or the limit over all logins, the step starts no agent: it ends with an error that names the agent to stop and the command that goes on. With `agents.concurrency = "adaptive"`, the limit over all logins of this rule is the ceiling: below it, the step waits, and the controller counts it as a phase that waits. While a working agent holds the rest of a limit, the step waits for that agent. A step that still waits for its agent when the engine stops waits for the end of that agent.
- One agent runs for each item at any moment, whatever its run, its queue and its login, because two agents never work in one worktree. If another agent of the item still runs, for example after a cancel and a resume, the step waits for its end, for at most five minutes. After 30 seconds the terminal names the item, the run and the process that the step waits for. At the limit, or at once if that agent was told to stop and did not stop in time, the step ends with an error that names the process to stop and the command that goes on. An agent that an earlier engine left counts too (see [After a crash](#after-a-crash)).
- The queues do not lend slots. The host never runs more than the sum of the two limits.
- One login can run one review phase and one implement phase at once.

The wait for the owner is outside the queue and holds no slot.

#### The places of the items queues

Each items queue has `agents.max_concurrent` places. An item that waits for a person gives its place back, so another item starts. The limit of a queue is `max_concurrent` plus the number of its items that wait for a person, and that number counts up to `agents.max_waiting`.

- An item waits for a person when `beehest status` shows its question. A wait for CI, a provider limit, a child run or a claim keeps the place. The wait after `hand_off` and an agent step that a cost cap holds show no question, so they keep the place too.
- When the answer comes, the item goes on at once. No new item starts until the open items are back under the limit. In that time, the library can log "Local running workflows on queue exceeds worker concurrency limit" once a second. This is not a fault.
- The agent queues keep their own limits. More items work at the same time, so edit steps and review steps run together more often, up to the sum of the two limits. More steps can then pass the check of a cost cap at the same moment.
- The engine reads the number from the store when it starts and every two seconds after that. It keeps no count, so a kill leaves no wrong number. A place opens and closes a few seconds after the question and the answer.
- If an item ends in those few seconds after an answer, one new item can start early. The open items of a queue never pass `max_concurrent` plus `max_waiting`.
- The `free` of `run_read` uses the same limit. The login of a waiting item does not count as busy.
- With `max_waiting = 0`, a waiting item keeps its place and its login.

#### The lease queue

A lease that a run holds across steps (`lease_take`) is a child run of the run, a holder, on the queue `lease`. The partition key is the project and the lease name, and the limit is 1, so one holder of a lease runs at a time. The start of the holder is the hold.

The holder reads the run that took the lease once each poll. It ends in success when the steps of that run have the mark `lease_release:<name>#<n>/free` of its id. It ends in error when the run is terminal in two polls in a row with no mark. So the end, the failure and the cancel of the run free the lease with one mechanism, at most two polls late. A cancel of the run reaches the holder through its children.

A take that waits the whole timeout cancels its queued holder and returns `acquired` false. A resume never reopens the holder of a take that timed out. A resume of a failed run reopens the holder, which ended in error, and rewinds the run to the take step, so the run takes the lease again before it replays the steps inside. A resume of a canceled run does the same when the cancel ended the holder of a take that did not time out. A holder that waits in the queue again, because an earlier resume stopped halfway, counts as ended.

#### The order in the queue

A phase waits in the order of its priority. Phases of one priority wait in the order they were queued.

One rule gives the place of a phase, a gate and a run of the queue `items`. The queue starts the lowest place first.

| Place | Who gets it |
|---|---|
| 0 | A run that `beehest resume` rewinds. |
| 1 | An item of severity P0. |
| 2 | A gate whose pull request has a person who waits (an open change request or an unresolved review thread). |
| 3 | An item of severity P1. |
| 4 | An item of severity P2. |
| 5 | An item of severity P3. |
| 6 | An item with no severity. |

So a P0 with nobody waiting comes before a person who waits.

A place never ages. A steady stream of runs in places 1 to 4 keeps a P3 item (place 5) and an item with no severity (place 6) waiting. The only limit is the concurrency cap of the queue.

#### Where the severity comes from

The severity is the field `severity` of the item (`P0` to `P3`, or `P?`). The run reads it in its first recorded step. No forge call sets a place.

- If two labels of a GitHub item name a severity, the first one that GitHub returns sets it.
- The step `spawn` reads the severity of each item it starts, so a tracker that cannot be read fails that step.
- The runs that `spawn` starts get their place from the tracker, in the recorded spawn step, so a replay queues the run with the same place.
- A phase and a run of `items` have no standing at hand, so they take the place of the severity alone.
- A run that `beehest resume` continues keeps the place that its row holds.
- A run that `beehest resume` rewinds keeps every message that was sent to it. A message that a dropped step took is unread again, an unread message stays unread, and a message that a step below the cut took stays taken. The replay takes the messages in the order that they were sent. A wait that the replay runs again takes the answer that it took before and does not ask again.
- A run that `beehest resume --on-this-build` moves reads as open from the first moment of the move. The mover marks the run in its DBOS row (the attribute `move`) and holds the file `move.lock` from before the cancel to after the rewind. Each move has an id: the mover writes it to the file `move.id` before it takes the lock, and each mark of the move carries it. Every read of a run status goes through one store view. The view reads a canceled run that carries the mark as open while `move.lock` is held and `move.id` holds the id of the mark. If the lock is free, or if another move holds it, the view reads the row again: a finished move shows the open run, and a mover that died shows the canceled run. A real cancel carries no mark and reads as ended at once. A message that arrives during the move waits in the inbox and survives the rewind.
- A run whose store refused a step record and its failure record has two step ids in a row with no record. `beehest resume` rewinds to the first of them. One step id with no record is no refusal: an event read that finds its value leaves one.
- A run that `beehest resume` rewinds is queued with place 0. The rewind of the library takes no priority, and the queue gives a run with no priority the value 0. Place 0 starts before every place from 1 to 6, so a rewound run starts first, ahead of a P0 item.

#### Turn and budget stops

When the agent CLI stops a run at `agents.max_turns` or `agents.max_budget_usd`, the step does not fail. Its output `stop` is `turns` or `budget`, and the workflow decides what follows. A run that reaches its context limit has the output `stop` `context` (see the next section). A run that a timeout ended has the output `stop` `timeout` only when the call sets `timeout_as_stop = True` (see [agent-runs.md](agent-runs.md#time-limits-of-a-step)).

#### Context stop

The keyword `max_context_percent` of the `agent` call takes a whole number from 0 to 100. 0, or no keyword, sets no limit. When the context of the run reaches that share of `agents.context_window_tokens`, the runner stops the agent and the output `stop` is `context`. The step does not fail.

- The context is the last turn of the main agent: `input_tokens` plus `cache_read_input_tokens` plus `cache_creation_input_tokens` of the assistant line. A sub-agent turn does not count.
- The window is `agents.context_window_tokens`, which defaults to 200000. A model with a larger window needs that key set, or the limit fires at a smaller share of the real window.
- The check runs when a line arrives, so a run can pass the limit by one turn. The first turn at or past the limit stops the run, even if a later turn would shrink the context.
- An agent CLI that reports no such figure never reaches the limit. Claude Code reports it. Codex, Gemini and OpenCode do not, so the limit has no effect on them.
- The workflow decides what follows. beehest does not start a replacement lane or write a hand-off note: the library does not give a workflow a hand-off.

`beehest resume` starts a new agent run with the same cap for each run. The cap of one agent run does not count across resumes. For the cap of an item run, see [Cost budgets](#cost-budgets).

#### Provider limits

When a provider limit (a rate limit or a spend limit) stops an agent run, the step does not fail. The phase ends with the outcome `limited` and records the limit in its `limit` field. The item run then waits for the reset and runs the same agent call again.

- The wait is in the item run, after the phase, so it holds no slot of the agents queue.
- The rerun is part of the same call. It uses no try of `output_tries`, and `earlier_calls` counts the call as one lane.
- The rerun keeps the login of the limited run, because the session of the run lives in the config folder of that login. It resumes the session of the limited run, as a start after a lost step does (see [Resume or start again](#resume-or-start-again)). The saved session wins over the `resume` keyword of the call. A limited run that named no session is followed by a fresh rerun with the note of the limit in the prompt.
- Before the rerun, the run cap and the tree cap are checked again. The limited run can spend money before the limit stops it, and that cost is in the sum.

For try `t` and run `k` (from 0) inside the try, the call records these steps:

| Step | When |
|---|---|
| `agent/caps` | In each phase, before the start marks: the look at the run cap and the tree cap. A stop ends the phase with `cap_stop` and no agent run. |
| `…/budget<t>.<look>` | After a phase that the caps stopped: the stop. A durable sleep follows, then a new phase. The look number continues across the runs of the try. |
| `…/limit<t>.<k>` | After a limited run. It holds `limit` (`kind`, `window`, `resets_at`, and `said`, the words of the provider), `login`, `wait_until`, `session`, `note` and the cost of the run. The `session` is the one that the limited run named, or the session that the run was given to resume when it named none: the session of a lost start, or of the limited run before it. The phase output records that session as `resume_of`. |
| `DBOS.sleep` | After each limit step, until `wait_until`. |

`wait_until` is fixed inside the limit step, so a restart during the wait sleeps only the time that is left and starts the agent once after the reset.

The limit step writes one `WARN` line in the engine log when the call waits. It names the item, the run, the login, the limit and `wait_until`, and for a backoff the number of tries. A restart of the engine writes no second line, and the later waits of one backoff write none.

| Case | What the step does |
|---|---|
| The limit has a reset time in the future | Sleeps until the reset time, then runs again. |
| The reset time has passed | Sleeps the least wait (one minute), then runs again. |
| The next run is limited again and its reset time has passed too | Fails. The error names the limit and the login. The reset time is wrong, and a loop on it has no end. |
| The agent gives no reset time, and the usage read of the pool gives one for the login | The phase takes the read time as the reset time of the limit and records it. The step then waits as for any dated limit. A replay never reads the usage again. |
| The agent gives no reset time, and the usage read gives none | Fails. The error names the limit and the login, and says to run `beehest resume <item>` when the limit is gone. |
| The provider is overloaded (limit kind `overload`) | The pool read is not asked. The limit step sets `wait_until` to the wall clock plus a backoff of 1, 2, 4, 8 and 16 minutes, one for each overload in a row. The status shows the overload and the time of the next try. |
| The overload goes on past the fifth wait | Fails with the error of the case with no reset time. A limit with a reset time between two overloads starts the backoff again. |
| A model provider of OpenCode refuses and names no reset time (limit kind `provider`) | Takes the backoff of an overload, and counts in the same row. After the fifth wait it fails, and the error quotes the provider. With a reset time it waits as for any dated limit. |
| The provider refuses for a reason that no wait cures (usage credits, a pause of the organization) | Fails at once, with no limit step. |

A pass of a round does not resume. Each error on this page that names `beehest resume <item>` names `beehest cancel --run <pass>` and then `beehest run <item>` in a pass, and the new run starts from the first step. When an item that the pass started has failed, the error also names `beehest cancel` for that item, because a new pass refuses an item whose last run failed.

The usage read is the one that the login pick uses, over the login of the run. It dates a limit only while the login is over a usage cap of the pool. A failed read fails the phase, and the error says to run `beehest resume <item>`. In the cases that fail, the phase is the failed step, and the run records no limit step. The phase input of a rerun after a past reset holds `reset_passed`, so the phase knows that a second past reset fails. The phase input of the rerun after the last wait of the backoff holds `backoff_over`, so a refusal of that run fails too. `beehest resume <item>` starts the call again as a new phase, as it does for any failed agent run. After the end of the backoff, each resume starts the agent once and adds no wait. The cost of the failed run counts once, in the cost record of a failed run.

### The `rewrote` output

Every agent call returns `rewrote`. It is true when the commit of the item folder before the agent started is not in the history of its commit after the run, so the agent amended, squashed or reset.

- The render step records that first commit once for the whole call. A replay keeps it, and every try of `output_tries` compares with it.
- A try that amends a commit of an earlier try of the same call is not a rewrite, because that history did not exist before the step.
- The render step fails when the item folder has no git commit, before the agent starts.
- `beehest status <run id>` shows `rewrote=yes` on the line of such a step.
- A record made before the render step kept the commit gives false.

### The `committed` output

Every agent call returns `committed`. It is true when the commit of the item folder after the run is not the commit it had before the agent started. A call that made no commit returns false.

- The push of the sync branch in the example workflow reads it: a resolve that made no commit ends on the head it started on, which is not a commit of the sync branch, so the workflow pushes nothing.
- A record made before the render step kept the commit gives false.

### The `uncommitted` output

Every agent call returns `uncommitted`: the paths in the item folder with changes that no commit holds when the step ends. Each path is one line in quotes, with escapes, so a file name cannot add a line to a prompt. The step `<name>/commit` records it after the commit of the engine.

- It lists the changes that make the gate refuse the folder, whichever step made them. An ignored file is in neither.
- The output holds at most 20 paths. Then one line gives the number left out. A path longer than 200 bytes is cut and has the mark `(cut)`.
- It is empty for a clean folder, for a step with `edits = False` and for a project with no repository.
- The engine deletes no file and commits none. A path in the list does not fail the step: the workflow decides.
- A record made before the field existed gives an empty text, and a replay reads the recorded list.

### Cost budgets

#### The cost of an agent call

Every agent call returns `cost_usd`: the cost in dollars that the agent CLI reports on its result line (`total_cost_usd` for `claude`).

When a Claude Code step resumes a session, that total holds the earlier runs of the session too. beehest takes away the cost that the item run holds for the session, in its step records and in the `spend` rows of its lost runs, and never counts less than the turns of the run itself (`model_usage_since_last_result`). The run cap sums the same records and rows, so it counts each cost that is taken away.

The total counts in full, or in a larger part, when a cost of the session is in no such record or row. A cap can then stop early and never late:

- A run that the engine lost before it reported its cost can count twice: at its cost cap or the price of its tokens, and in the total of the run that resumes its session.
- A session of another item run has no record in this run.
- A run whose edits the agent CLI refused has a cost on record and no session.
- A Claude Code that does not report the cost of each turn does not show whether its total holds the earlier runs.
- The step records or the ledger cannot be read.

| Case | Result |
|---|---|
| The CLI reports no cost, or a dry run | `cost_usd` is 0. |
| The CLI reports tokens and no dollars | beehest multiplies the tokens by the price of the model: the `price(...)` of `runners.star` ([configuration](configuration.md#price)), or else the row of the table `internal/agent/prices.json`. `cost_estimated` is true. A CLI that reports 0 dollars reports no dollars. |
| A run of Claude Code ended with no cost, and the count of the answers in its transcript is whole | The tokens of the answers count at the price of the model, and `cost_estimated` is true (see [the tokens of the answers](#the-tokens-of-the-answers)). The three rows below then do not apply. |
| A stop or a crash of the engine ended the run before it reported a cost | The run counts at its cost cap: the lower of `max_budget_usd` of the call and `agents.max_budget_usd`. `cost_estimated` is true. With no cap, `cost_unknown` is true. |
| A timeout or a cancel ended the run before it reported a cost | The run counts at its cost cap, and `cost_estimated` is true. With no cap, `cost_usd` is 0. For a Claude Code run that named its session, `cost_unknown` is then true. |
| The context cap ended the run before it reported a cost | The run counts at its cost cap, and `cost_estimated` is true. With no cap, `cost_unknown` is true. |
| A timeout, an idle timeout or the context cap stopped a Claude Code from 2.1.346, which wrote its cost after the stop | The run counts that cost, and `cost_estimated` is true (see [the cost of a stopped step](#the-cost-of-a-stopped-step)). |
| A stopped run wrote a cost only before the stop | The run counts the higher of that cost and its cost cap, and `cost_estimated` is true. With no cap, the run counts that cost, and `cost_estimated` is true. When the engine stops before the step is on record, the sums show no estimate mark for this run. |
| A Claude Code run wrote the cost of a turn, started a later turn and ended with no cost for it | The same as the row above. |
| The model has no declared price and no row in the table | No estimate. `cost_unknown` is true, which is not the same as a cost of 0. |

The three outputs `cost_usd`, `cost_estimated` and `cost_unknown` form one cost. Every place that shows, records or sums a cost carries all three: the step lines, the cost record of a failed run and the sum of the run. A sum that holds an estimate shows `(estimate)`. A sum that holds an unknown cost shows `(some cost unknown)`.

Every agent call also returns `input_tokens`, `cached_input_tokens`, `output_tokens` and `reasoning_tokens`: the token counts that the agent CLI reported for the run. `input_tokens` holds the cached tokens and `output_tokens` holds the reasoning tokens. Claude Code reports the counts of one turn on its result line, with no reasoning count, so `reasoning_tokens` is 0 for it. A run has one turn for the prompt, and one more for a message that arrives as the turn ends. A usage object with none of the four counts is a shape that beehest does not know, so it gives null counts. beehest adds the counts of the result lines of a Claude Code run (`model_usage_since_last_result`), and takes the cost from the last line, because that cost covers the whole run. A Claude Code that does not report the counts of each turn reports a total (`modelUsage`), and beehest takes the last one. Codex reports the counts of the whole thread on its result line. A step that starts a new thread reports only that thread. A step that resumes a Codex thread, with the `resume` keyword or after a lost run, reports only its own run: beehest takes away the last `token_count` total that the rollout file of the thread holds when the run starts. A rollout file that is missing, or that holds no total, takes away nothing. OpenCode reports the counts of each step, and beehest adds them. A CLI that reports no counts, a dry run and a step record made before version 17 of the agent module give null for each count, which is not the same as a count of 0. A count that a record holds below 0 reads as 0.

The stored spend of a run, which is the cost record of a failed run and the sum of the run, carries the four counts beside `cost_usd` and one more field, `tokens_counted`. `tokens_counted` is true when the CLI reported at least one count, even when every count is 0. It is left out when false. A reader tells a run with no report from a run with counts of 0 by this field, or by null counts in the step outputs.

When a run has a cost cap and its CLI does not cap dollars itself, the run does not start if its model has no price. A run cap and a tree cap stop the next step after a cost that is unknown, because the cap cannot be checked. A cost is unknown when its model has no price, when its recorded cost cannot be read, when the engine or the context cap stopped a step with no cost cap, or when a step with no cost cap ended with a count of its answers that is not whole. The stop message names which.

All three caps count an unknown cost as free when the config declares its model free. The check does this only when every execution with no cost in the sum of the cap ran a free model. The model comes from the render step of the call, which must have ended before the execution started. A cost that cannot be read stays unknown. The check writes nothing.

A forked run copies the records of its origin and no ledger row. Its run cap therefore reads the executions of the run and of each run that it was forked from, up to the first run, and every one of them must be free. The cost stays unknown when an origin run cannot be read. It also stays unknown when a step with an unknown cost has no execution in the ledger. An execution of the same call name anywhere in the chain counts, so if the ledger lost the rows of one run only, a paid step with no price can count as free. Nothing in beehest deletes such rows.

The cost is recorded in the phase and in the read step of the agent call, and in the limit step of a run that a provider limit stopped. A replay returns the recorded cost and never asks the CLI again. The agent step of a failed run records its cost in the same record as its error, so a stop after that record loses no cost. A run that fails before its result line leaves no cost, unless it is a Claude Code run that named its session (see [the tokens of the answers](#the-tokens-of-the-answers)).

#### The tokens of the answers

The output of a Claude Code step holds a placeholder for the output tokens of an answer. The transcript of the session holds the count of each answer, one line for each content block, all with the id of the answer. When a run ends with no result line, beehest counts the answers that the transcript holds from the start of the run, each id once, at the price of the model of the step. A write to the cache costs 1.25 times an input token when it lives 5 minutes, and 2 times when it lives 1 hour or names no lifetime. A run that a timeout, a cancel, the context cap, a stop of the engine or a crash of the CLI ended is such a run.

The count serves only when it is whole: each answer has a stop reason, no answer is to come, every answer comes from one model, which is the one that the CLI named at the start (the answers can add the date of a release to that name), no subagent wrote and the session was not summarized. A run that named its session and left no answer on disk has no whole count either. A count that is not whole, or a model with no price, counts the cost cap when the run has one, also after a crash of the CLI. With no cap, `cost_unknown` is true. So a stop while the model writes an answer counts the cap, and a stop while a tool runs can count the tokens. The four token outputs of such a run hold the counts of the answers that the transcript holds.

The count sees only the transcript as it is when the run ends. It does not see the fee of a web search, a call that the CLI does not write there, or an answer that the CLI had not written yet when the run was killed.

After a stop or a crash of the engine, the next start of the step prices the newest lost run from the transcript before it looks at the caps, and writes it to the `spend` row. The row keeps its empty session, so the sums still show an estimate. It has no record of the model that the CLI named. So it checks only that the answers come from one model, and prices them as the model of the step.

#### The cost of a stopped step

A Claude Code from 2.1.346 writes the cost of its run when it gets an interrupt signal (SIGINT). When a timeout, an idle timeout or the context cap stops such a step, beehest sends SIGINT and waits at most 5 seconds before it kills the process group. The step counts the cost that the CLI wrote, as an estimate. A cancel, a stop of the engine and the end of a claim kill the group at once, also during these 5 seconds. An older Claude Code, Codex, Gemini and OpenCode are killed at once, and their cost is counted as the table above says.

The figure can be lower than the money that the step spent. The CLI estimates an answer that was still in progress, and it can leave out the work of a subagent that was still at work. So the count can be too low by at most one answer for each agent that worked at the stop.

A stop of the engine kills every agent as soon as it cancels their runs, and a crash gives the agent no signal. An agent step that either one ends seldom reports its cost. So the engine writes the most that the step can spend before the agent starts, and the reported cost takes its place when the agent ends.

- The `spend` row of the execution starts with the cost cap of the run as its cost, and with no session. A model that the config declares free starts with 0. A run with no cap starts with no cost.
- A row with a cost and no session is an estimate. A row with no cost and no session is an unknown cost.
- When the next engine finishes the phase, the output of the phase holds the cost of the run and of each lost run before it. So `beehest status` shows the sum with `(estimate)`. While a cap holds the step back, no agent runs, and the output of the phase holds no cost.
- The tree cap and the week cap sum the `spend` rows. The run cap sums the step records and adds each row of the run that no step record and no failed run counts. So the three caps count the same lost runs, also after a cancel and a resume.
- A cap can stop early after a restart, because a lost run seldom spent its whole cap. It can stop late by the error of an estimate (see above).
- The message of a cap names the dollars of its sum that are in steps with an estimate or a cost cap. The tree cap and the week cap know this only for lost runs, so the message says "at least".
- An agent that never started, because the engine stopped just before, also counts at its cap.
- Set `agents.max_budget_usd` when you set any of the caps on a sum. Without it, one crash, one stop at the context cap or one Claude Code run with a count that is not whole makes the cost unknown, and the next step under a cap does not start. Codex and Gemini have no option to cap the cost, so with them a step under this cap does not start: leave it at 0.
- To go on after such a step, set each cap that the message names to 0, restart beehest and run `beehest resume <item>`. While one of these caps is on, the check refuses each later step under it.

#### The three caps

Three caps use the cost.

**The cap of one agent run: `max_budget_usd`.** This keyword of the `agent` call takes a number of dollars, 0 or more. 0 means no cap.

- The engine passes it to the budget option of the agent CLI (`--max-budget-usd` for `claude`), and the CLI stops the run. beehest runs no timer to stop it.
- When `agents.max_budget_usd` is also set, the lower value goes to the CLI.
- A run that the cap stops ends with the output `stop` set to `budget`.

A CLI with no budget option refuses the run, unless it reports the dollars of each step on its output. Then beehest adds them up and stops the run when the sum passes the cap. The run can pass the cap by the cost of one step. For this sum:

- A line that reports a dollar amount of 0 or less adds nothing.
- The dollars of a line past the line length limit are lost.
- A missing cost never counts as 0. A capped run ends as a budget stop with a note when it exits and no line reported a cost, or when the last line, read after the exit, takes the sum past the cap.
- A run that crashed and reported no cost stays a failed exit, not a budget stop.
- A budget stop keeps the session, the last message and the forbidden-command violations of the run.

**The cap of one item run: `agents.max_run_budget_usd`** (or `BEEHEST_AGENTS_MAX_RUN_BUDGET_USD`). It caps the sum for one item run.

- A child workflow that the run spawns starts its own sum at 0. The cap applies to each sum alone.
- Before an agent step starts, the engine adds the `cost_usd` that the earlier agent steps of the item run recorded, the cost of each run that a provider limit stopped, and the cost of each run that failed.
- If the sum is at or past the cap, the step waits before it starts. The run stays open and the step is not a failure. The stop names the cap and the spent sum.
- The check runs only when a step starts, so one step can pass the cap by its own cost. The cap of the step (`max_budget_usd`) or the global cap limits that. With neither set, a step has no limit.
- Each look at the caps is the first recorded step of the phase, `agent/caps`, after the claim and before the start marks. A stop ends the phase with no agent run. The item run records the stop in a step named `budget` and sleeps durably before it queues a new phase, which looks again. A step that started under the cap does not stop on a replay after the cap changes.
- While a cap holds a step, the item run queues one phase with no agent run for each look: at most one a minute. The phase holds a slot of the agents queue only for the look.
- The check reads the cap from the config of the engine that runs it. To resume a held round, raise the cap (or set it to 0) and restart the engine.
- A cost that is unknown for an earlier step still fails the step, unless its model is declared free: the cap cannot be checked against it.
- The sum comes from recorded costs, so a replay gives the same answer. The cost of a failed run goes to the DBOS stream `failed_runs` of the item run. A rewind keeps the entries of a stream, so after `beehest resume` the sum still holds the cost of the failed run. The resume starts the call as a new phase, which opens with its own look, so the rerun of the agent step looks at the caps first and counts the cost.

**The cap of an item tree: `agents.max_tree_budget_usd`** (or `BEEHEST_AGENTS_MAX_TREE_BUDGET_USD`). It caps the sum for the root run and every run it spawns.

- The sum is read from the ledger: the `spend` rows of the tree, one for each agent execution, with the id of the root run. A restart and the retention of the runs keep it.
- An execution that a stopped engine left counts at its cost cap, or at the price of its tokens when the next start can count them all. With no cost cap, or with a model that has no price, the row has no cost. An unknown cost fails the check as it does for the run cap. An execution that runs in this engine adds 0 until it ends.
- The tree cap and the week cap count a step whose code panics at its cost cap.
- At the start and at the end of an agent step, the engine writes to the ledger. Each write takes at most 30 seconds, the wait for a connection included. If the write at the start fails or reaches the limit, the step ends with an error and no agent starts. If the write at the end fails or reaches the limit, the row keeps its cost cap and the log of the engine says so. The caps count the cost of the step while that write runs. On Postgres these writes use at most 4 of the 8 connections, so the sums and the workflow engine still get one. When 4 writes are stuck, the next one waits for its turn, within its 30 seconds.
- A spawned run uses the cap of its root. It does not start a new sum and cannot raise the cap.
- The rule and the wait are the same as for the run cap. Both caps apply when both are set.

**The cap of a week: `agents.max_week_budget_usd`** (or `BEEHEST_AGENTS_MAX_WEEK_BUDGET_USD`). It caps the sum for all items of the store in the last seven days.

- The sum reads the `spend` rows of the ledger. No run record is read, so the cost of a check does not grow with the history of the runs.
- A cost counts when its agent execution started at or after the time of the check minus seven days. An execution that started exactly seven days ago counts.
- An execution that a stopped engine left counts at its cost cap, or at the price of its tokens when the next start can count them all. With no cost cap, or with a model that has no price, the row has no cost. An unknown cost fails the check. An execution that runs in this engine adds 0 until it ends.
- The rule and the wait are the same as for the run cap. The stop has the scope `week`. All set caps apply.
- An agent that runs now adds 0 to the sum. Two agent steps that start at the same time both read the same sum, so both can start under the cap. The overshoot is at most the cost of the steps that run at once.
- The retention of the runs (`agents.retention_days`) never changes the sum, because the ledger is a separate file.
- The sum covers beehest recorded costs only. The usage windows of a subscription are not read.

#### A round needs a cap

A round chains passes and starts many items. A round does not start unless `agents.max_week_budget_usd` is set, or `agents.allow_uncapped_rounds` is true. The message names both and the file to write them in.

- The other three caps do not limit a round. Each step, item run and pass starts its own sum, so their total grows with each pass.
- The refusal covers each new run of a round: `beehest run`, `beehest round continue`, `beehest round restart`, `beehest fork`, `--on-open replace`, and a `spawn` of a round item. A refused start cancels no run.
- A run of a round that is open goes on: `beehest run` and `beehest round continue` join it, an engine recovers it, its passes chain, and `beehest resume` continues it. A stop in the middle of a round loses the work of its lanes.
- A run of one item is not a round and needs no cap.

**The stop in the status.** `beehest status <run id> --json` shows `cap_stop` with `scope` (`run`, `tree` or `week`), `cap_usd`, `spent_usd` and `note` on the run, and on the line of the held agent step, while the run reads `running`. The stop goes away when a phase of the step finds no stop at its look, before its agent ends.

**The wait for a provider limit in the status.** While an agent step waits for a provider limit to reset, `beehest status <run id> --json` shows `limit_wait` with `limit`, `login` and `wait_until` on the run and on the line of the step. The run reads `running`.

#### Not covered

- A cap on the usage windows of a subscription. The week cap counts recorded costs.
- The check starts no agent step late and stops no agent step that already runs. The cap of one agent run does that.

#### The swarm example

`examples/swarm` caps the spend of one swarm with `agents.max_tree_budget_usd`, because the parent and its child runs are one item tree.

- At the cap, the engine holds each agent step that has not started. An agent step that started finishes.
- The parent reads the file `STOP` before each pass. When the file exists, the parent starts no new run.
- The parent files one item for each backlog line and starts the ready items by priority within `queue.free`.
- It lands the finished pull requests with one `merge` for each priority, `P0` first.
- A conflict gets a fix item at most twice, then the status `hold`.

### Fix rounds

The file `review_fix.star` of the remediation example sets the fix rounds. `examples/remediation/workflow.star` calls `review_fix` with `rounds` from the project setting `fix_rounds` (see [Fix caps across runs](#fix-caps-across-runs-earlier_calls)).

#### Two levels: candidates and scoped fixes

The loop has two levels. The outer level makes candidates, and `rounds` caps them. The inner level runs scoped fixes with no gate, up to `MAX_INNER = 3` times for each candidate.

The inner level runs in this order:

1. The agent `fix-scoped-<n>` fixes the open findings. It runs first only when findings are due: the violations of the implementer, or the findings that sent the last candidate back.
2. The fresh agent `scoped-review-<n>` reads the head with the scope "the diff of the last fix". It writes only a verdict. When no findings were due, no fix ran: that first review of candidate 1 is `scoped-review-implement`, with the scope "the diff of the implementer".
3. An approve with no violations ends the inner level. A `changes` gives the findings of the next scoped fix. After the third scoped review, the head is the candidate, whatever the verdict. The findings of that review go with any findings of the full checks to the next fix, and its violations keep the full review from a clean approve.

A fix that leaves changes with no commit (`uncommitted`) gets no scoped review. The next scoped fix gets the paths, and that turn counts in `MAX_INNER`. The next scoped review reads the diff since the last review, also when that review belongs to the candidate before it. The same rule sends an implementer back that left changes. If the last scoped fix of a candidate leaves changes, the candidate gets no gate and no other check, and its paths go to the next candidate. When the rounds end, the result field `uncommitted` lists the paths that are still there, and the question of the example to the owner names them.

A fix that makes no commit leaves the commit that was judged already. The loop never pushes that commit again. The item goes on hold with `hold_unmoved` (see [workflow-files.md](workflow-files.md#hold_unmoved)) in two cases:

- The gate failed at this commit. The answer `run the gate again` makes the commit the candidate at once, with no scoped review.
- The last review read this commit and sent the findings, one of them is still open, and the fix claims none as `resolved` or `wontfix`. The answer `review the commit again` starts a scoped review of the whole change, because the diff since the last review is empty.

An answer for the agent starts another fix in the same turn, in the session of the fix that asked when a fix resumes a session. It does so up to `HOLD_ASKS` times, and then the loop refuses. The answer `stop the run` records the stop `fix` with the code 9 and ends the loop with `stopped`. A claim and a commit that no review read go to the next review, and changes with no commit go to the next fix, so none of them asks. A void gate keeps its reruns. The question sits behind `patched("unmoved-fix-<n>-<commit>")`, so an open run that is past the fix goes on as it was recorded.

Each candidate then gets the full checks once, in this order. The first entry with findings sends the candidate back to the inner level, and the entries after it do not run.

1. The gate `candidate-gate` on the base. A void result reruns as `candidate-gate-void-<n>`. A void result with a host cause reruns as `candidate-gate-host-<k>`; see "The host loss limit".
2. The checks before review `candidate-before-review`, which compare the head with `origin/<base>`. Their `command` steps are `candidate-before-review-ancestor`, `-paths` and `-keywords`. A closing keyword in a commit message is a refusal that no new commit repairs, because a fix adds commits and never rewrites history. The loop then stops the item at once with a stop text that names the commit, the issue and the repair (rebuild the branch without the keyword), lists every other finding of the same check so that one rebuild repairs all, and spends no fix round.
3. The function `lane_check` of the caller, called with the lane that made the head. The example checks the report of the lane (`candidate-lane-report`). With `lane_check_first`, as in the example, this check runs before the gate, as the first of the full checks.
4. Each function in the list `checks` of the caller. The example passes its mutation run.
5. The fresh agent `candidate-review` reads the whole pull request at the head that the gate passed (`pin` is that head).

With `gate_when_ready`, as in the example, two rules keep work out of the loop that cannot be the last:

- If the third scoped review left a finding with the severity `blocking` open, one more fix is certain. The candidate gets no check and no gate, and it goes back to the inner level with that finding. It uses up one of the `rounds`, so the cap stays the same. Another severity does not stop the gate.
- If a scoped review approved the head and only `lane_check` sent it back, and the fix made no commit, no second scoped review reads the same head.

Neither rule lets a head skip the full checks: the loop ends only with a head that has a green gate and an approve of the full review.

The loop ends when the full review approves and no lane run left a violation. If `rounds` candidates did not end it, the loop is exhausted.

With `lane_check_first`, a candidate whose head passed the last gate of the loop keeps that result and starts no gate, if the item folder is clean. This happens when a fix makes no commit, for example a fix that only writes its report again, or one that only removes the files that the fix before it left. The step `candidate-folder` reads the folder and uses no global ignore file, as the gate does. If the folder has a change with no commit or an untracked file, or if git cannot read it, the gate runs and refuses the folder as before. A gate that failed runs again at the same commit only when a person asks for it, and a void gate runs again by itself. The answer of the person holds until that gate runs, also when `lane_check` sends the candidate back before it. The other checks run again too. The engine does not reuse a candidate gate by itself (see [gate.md](gate.md)).

A kept result is for the base that its gate read. The loop does not compare the base again, so a base that moved after that gate is judged at the landing only.

- A gate that ran and failed gives its report as the findings for the next scoped fix.
- A gate that could not run stops the item with an error.
- The fix prompt gets `round`, the fix round. The fixes after candidate k are round k, and the fixes inside candidate 1 are round 1.

| Fix round | The `fix-scoped-<n>` agent |
|---|---|
| 1 to `escalate_after` | Runs on the step `fix`. It resumes the session of the last lane when `fix` and `implement` use the same runner: the `implement` agent for the first fix, then the last fix. If the runners differ, it starts a fresh agent. |
| After `escalate_after` | Starts a fresh agent on the step `fix_late`. With no `fix_late` entry, it starts a fresh agent on `fix`. |

`escalate_after` is 3 by default (`FIX_ESCALATE_AFTER`). A session belongs to one login, and a resume on another agent fails. So a fix resumes a session only when both steps name the same runner, or both name none and use the pool. A fix that was handed off ended in a fresh session, so the next fix resumes that one and not the full session before it.

#### The steps and the limits

The loop holds no model name. The argument `steps` of `review_fix` is a dict from a step name to `{"model": text, "runner": text}`. The entries `implement`, `review` and `fix` are required. `design` is required when the call has a `design_prompt`. `fix_late` is optional. A missing or blank model is a refusal that names the step. A runner that is empty or left out means the pool pick. An entry may also hold `fallback`, the fallback of its agent calls (see the `fallback` keyword of `agent`). The loop drops a `family` in it. A step with a runner never reads the pool, so the usage caps of the pool do not apply to it, for a Claude runner too.

The four limits are arguments of `review_fix`. The constants of the same names in capitals are the defaults.

| Argument | Default | Meaning |
|---|---|---|
| `design_after` | `DESIGN_AFTER`, 2 | The fixes on one mechanism before the design step. |
| `void_reruns` | `VOID_RERUNS`, 2 | The reruns of a void gate before the loop asks the owner. |
| `void_asks` | `VOID_ASKS`, 3 | The questions to the owner about a void gate. |
| `escalate_after` | `FIX_ESCALATE_AFTER`, 3 | The last fix round on the step `fix`. |

`examples/remediation/workflow.star` reads both from the project file. The table `STEP_DEFAULTS` of the example is the one place that names a model: plan `opus`, implement `sonnet`, review `opus`, fix `sonnet`, fix_late `opus`, design `opus`, take_review `opus`, sync_review `opus`, sync_resolve `opus`, queue_audit `sonnet` and settle `sonnet`. The claim audit, which reads the comments of an item before the plan, and the domain audit, which reads its title and body, have no entry of their own: they use the model and the runner of `queue_audit`. `vars.round.steps` overrides the model, the runner or both of any step, and a step that sets either names its `family` as text. A step with neither has the family `claude`. `vars.round.design_after`, `void_reruns`, `void_asks` and `escalate_after` set the limits, each a whole number from its least value to 100. The example refuses an unknown step, an unknown field, a model that is not non-blank text, a runner that is not text, a family that is missing or blank on a step that sets a model or a runner, and a limit out of range, each with the path of the key. It also refuses a review step of the same family as the `implement`, `fix` or `fix_late` step, and the error names both steps. `vars.round.review_family_waiver` holds the reason that lets such a review pass, and the run publishes a waiver that the project states. Two steps that both name no family are the default tiers. For that pair a project with no waiver gets the waiver "Claude Code tiers: one family by design". `beehest check workflow <file> --project <name> --dry-run` shows each refusal.

The status caps follow from `rounds`: the review cap is `rounds * (MAX_INNER + 1)` and the fix cap is `rounds * MAX_INNER`.

#### The `base` and `checks` arguments

The keyword `base` of `review_fix` is required: the base branch of the item. The gate of each candidate runs on it.

The argument `allow` of `review_fix` is the list of globs that a fix may change. The default `None` is no scope. A list that `before_review` refuses, the empty list included, stops the item before the first step of the loop, with the text of `before_review`.

The argument `checks` is a list of functions of one argument, the passed gate. Each one returns an empty text for a clean head, or the findings as text.

#### The result of the loop

The result holds `head`, the commit that the last step of the loop judged. A scoped review can reject or a guard can stop before the first gate. Then `gate` is `None`, and `head` is the head of the last lane run. So a caller that holds the item reports `head`, not `gate.head`.

The result also holds `lanes`, the list of the fix agent results in the order they ran. It is empty when no fix ran. The caller reads the outputs that it declared with `fix_outputs`, such as the reds that a lane did not cause. The caller holds the result of the implement agent already.

#### The host loss limit

A void gate has a host cause when its `host_loss` is not empty: the engine proved that the host job of the gate was lost. The gate gave no verdict about the code, and the host is not the fault of the item.

- The loop reruns the gate as `candidate-gate-host-<k>`, with `k` from 1 for each call of the gate. The rerun takes no plain attempt: `void_reruns` and `void_asks` count only the voids with no host cause, and the fix round does not change.
- The loop reads `host_losses` of the gate result, the count of the engine. It keeps no count of its own.
- `HOST_LOSS_LIMIT` is 5, one constant in `review_fix.star`. A void gate whose `host_losses` is at or above the limit is not rerun. No fix agent reads its report.
- The result of the loop then has `host_lost = true`, with no `held` reason. The caller decides what the loss costs.
- The result always has `host_losses`, the highest count that any gate of the loop read. A passing rerun reads 0, so the loop keeps the maximum.

#### Review verdicts

A review verdict is `approve`, `changes` or `reject`.

A `reject` from a scoped review or the full review ends the loop at once with no more fixes. The loop returns `rejected = true`, and the example holds the item with the text of the review as the reason. The full review runs only after a passing gate, so a failing gate gives no full review and one scoped fix first. With `follow_ups = "forbid"`, open findings do not turn a `reject` into `changes`.

#### The `guard` argument

The argument `guard` of `review_fix` is a dict of `base`, `stacked_on`, `hold`, `own` and `own_draft`. It turns on a `preflight` call with `base` and `stacked_on`, then a `claim_stop` call with `hold`, `own` and `own_draft`, before every review, design and fix agent. The calls are named `before-scoped-review-<candidate>`, `before-fix-<candidate>`, `before-design-<candidate>` and `before-review-<candidate>`.

- The call passes the head that the next agent reads, which is the head of the worktree. So a loop with a pull request needs each fix pushed before the next review.
- `stacked_on` is the branch of the open parent of a stacked pull request. The pull request may target that branch or `base`, because the forge moves it to `base` when the parent merges. Any other base is a stop.
- A stop is a result. The loop returns `stopped = true` and starts no more agents.
- The run reports the step, the exit code and the reason, as the stop at the intake does.

#### Fix caps across runs: `earlier_calls`

The builtin `earlier_calls(call = "<name>")` returns `count`: the number of `agent` calls with that `name` that the item started before this run. It reads the `spend` rows of the ledger, so it counts the calls of runs that the retention deleted. A new try of a call and the rerun after a provider limit are part of the same call. It is a recorded step, so a replay keeps the count of the first start.

A candidate counts as spent when its first agent starts: its first scoped fix `fix-scoped-1`, or `scoped-review-implement` when no findings were due. Each candidate makes one of these two calls once. The function `candidates_spent()` of `review_fix.star` adds up both calls in the other runs of the item, and the example loads it. The first candidate reviews the implementer, so `fix_rounds` fix rounds need one candidate more. The example passes:

```
rounds = max(fix_rounds + 1 - candidates_spent(), 0)
```

- The merging stream does not count the candidates that another stream spent on a pull request that it handed over, so its own review always runs.
- An earlier run that ended early leaves the candidates that it did not start. A run that spent one candidate of `fix_rounds = 2` leaves two.
- A run that stops after the first fix of a candidate and before its scoped review still spends that candidate.
- After the cap, a run gets no candidate. The loop starts no review and no fix lane, and the example asks the owner to rule on the open findings.

#### The `review_check` argument

The argument `review_check` of `review_fix` is a function of one argument. The loop calls it with each full review whose verdict is not `reject`. Scoped reviews write only a verdict, so the loop does not call it for them.

- An empty text goes on.
- Any other text ends the loop at once with `held` set to it and no more fix lane. The example holds the item with that text.

The example passes a function that compares the regression count of the review with the count of the plan.

#### The design round

The design round needs the argument `design_prompt` of `review_fix`. The default is an empty text, which leaves the round off. The example passes `design_prompt = "prompts/design.md"`.

- Without it, the review declares only the output `verdict`, and the loop is the plain loop.
- With it, the review also writes the output `mechanism`: the file path (it may add `:function`) that its open findings are about, or an empty text. The loop keys on the part before the first colon. A review prompt that writes no `mechanism` fails when `design_prompt` is set.
- With it, the review also writes the output `dependency`: the name of the dependency that its open findings blame (a module path, a package, a tool, or the file that pins it), or an empty text. The agent judges it, and the loop reads the part before the first colon. A review prompt that writes no `dependency` fails when `design_prompt` is set.

The loop counts the scoped fix steps of each mechanism as it runs, so no second counter exists beside the candidate. When a mechanism had two fix steps and a review still asks for changes on it, the next step is a `design` agent step with the prompt `design_prompt`, not a fix. Scoped reviews write the output `mechanism` too, so the count includes the fixes inside one candidate.

A review that names a dependency sends its findings to the design step before the next fix, with no fix count needed. The dependency name is the mechanism of those findings, so the fix counts and the `keep` decisions of the loop are kept under that name: after a `keep`, a later review that blames the same dependency goes to the fix. A dependency and a file are two names. A `keep` for one does not cover the other, and each gets its own design step. A review that blames a dependency and writes an empty `mechanism` still routes. The design step spends no fix round, so a dependency finding from the last full review of the last candidate ends the loop exhausted, with no design step. A run that recorded a review before this change cannot resume under a `design_prompt`. Start the item again.

The design step writes a `decision` (`keep`, `replace` or `delete`) and a `reason`.

| Decision | Result |
|---|---|
| `keep` | The fix runs with the reason. The design step does not run again for that mechanism. |
| `replace` or `delete` | The loop ends with `design` set. The example holds the item with the decision as the comment. |

A finding on another mechanism, and a finding with an empty mechanism, keep the normal fix rounds. The orchestrator ledger (`remedy ledger rounds`) holds the same rule for lanes.

#### The `review_problem` argument

The argument `review_problem` of `review_fix` is a function of two arguments: a review whose findings have the right form, and whether this is the first answer of that review. The loop calls it for each scoped review and each full review. A text that it returns is what is wrong, and the review gets its second try. When the second try is also wrong, the run stops. So a function that does not want to stop the run returns an empty text for a second answer. The current example passes this argument. A workflow folder that holds its own copy of `review_fix.star` from before the argument loads that example, and the run stops at the first `review_fix` call with `unexpected keyword argument "review_problem"`. Take the new copy of the file or keep the older example. Finish or cancel each open run before you update the program: the batch audit has no patch step for a run of an older build.

#### The `review_outputs` argument

The argument `review_outputs` of `review_fix` (default: an empty list) names more outputs for the review to write beside the verdict.

- The returned `review` holds each one as a field. A workflow reads a field of the review, such as a count, and does not parse the text of the report.
- The review prompt must ask for each one. A review that leaves one out fails like a review that leaves out the verdict.
- A dry run writes the text `0` for each output that is not the verdict, unless the fixture of the run sets it (see `beehest check workflow`).

#### The `fix_outputs` and `lane_check` arguments

The argument `fix_outputs` of `review_fix` (default: an empty list) names more outputs for each fix agent to write. The caller declares the outputs of the implement agent on its own `agent` call. The fix prompt must ask for each one, and a fix that leaves one out fails like a review that leaves out the verdict.

The argument `lane_check` (default: none) is a function of one argument, the lane that made the candidate head: the result of the implement agent, or of the last fix agent. It runs for each candidate after the checks before review and before the list `checks`. With `lane_check_first = True` (default: `False`) it runs before the gate, so a finding costs no gate. A workflow that turns it on while runs are open passes `lane_check_first = patched("<name>")`: a run that is past the call keeps the check after the gate and a gate for each candidate, and replays. The example does this. It returns an empty text for a clean lane, or the findings as text, which send the candidate back to a fix. The example reads the output `report` of the lane and checks it with `remedy report --before-review`, which also needs a `## Before review` section.

The argument `lane_asks` (default: none) is a function of one argument, each fix agent right after it ran. It returns the note for the owner that the fix wrote, or an empty text. It calls no builtin but `struct`, as the `output_check` of a fix calls it too, and the lists of a fix with a note are not checked. A note ends the loop with the result field `asked` set, before the ledger and the push of that fix, and no more agent starts, unless `lane_answers` is set. The loop does not push that fix and does not read its violations, and `head` of the result is the head of that fix. The caller holds the item with the note (the library function `hold_item`). The example reads the output `hold` of the fix.

The argument `lane_answers` (default: none) is a function of four arguments: the fix agent that asked, its note, the number of the answer in the run, and a dict of the keywords that resume the fix agent (model, runner, outputs, `output_tries`, `output_check`, label and the scope). It holds the item, waits for an answer, and returns the fix agent that it resumed with it. That result replaces the fix: the loop reads `lane_asks` of it again, and goes on with the ledger and the push. The wait changes no counter of the loop. A fix that asks `HOLD_ASKS` times and is answered each time, and then asks again, ends the run with `REFUSE:`. The violations of each fix that asked go in front of the violations of the resumed fix, so the reviews still see them.

The argument `fix_agent` (default: none) is a function that starts each fix agent in place of the `agent` builtin, with the same keywords. None starts each fix with `agent`. The example passes a function that calls `handoff_agent`, so a fix that stops at its context cap is followed by a note step and a replacement (`fix-scoped-<n>-note-<m>`, `fix-scoped-<n>-<m>`), and all fixes of the item share one count of replacements with the implement step. A fix whose resumed session is full gets a fresh session that the count does not hold.

A caller that passes none of these arguments gets no extra output and no extra step.

#### Violations of the lane runs

The loop also gates on the violations of the lane runs. The latest violations are `impl.violations` before the first fix, and after that the violations of the last scoped fix.

- When `impl.violations` is not empty, the first scoped fix runs before any review. It gets them as findings.
- Each review reads the latest violations.
- When they are not empty, the next scoped fix runs, even if the review approves. It gets them ahead of the review text as findings.
- The loop does not end while they are not empty. So a hit in any lane run forces one more scoped fix and one more review of it.
- If the violations are still not empty after the last candidate, the loop is exhausted and the owner rules.

#### The wait for the owner

If the loop used all its rounds, the `exhausted` field of its result is true. The `wait` call in the example then sets a question for the owner and waits for an answer on the inbox of the run. When the checks before review refused the last candidate, the question holds their findings, which the ledger does not. `beehest status` shows the question. `beehest answer <item> <text>` sends the answer. The `settle` agent step applies the answer, and the run continues.

**Deadline.**

- With no `timeout` argument, the wait keeps waiting until someone answers. It has no deadline. The engine renews the take every seven days, and that renewal ends nothing.
- The `timeout` argument sets the deadline of a wait. To bound the owner wait of a `wait` step, set `timeout` in that step. It does not bound the owner wait for a lost job, which `docs/design/hosts.md` describes.
- With `timeout = "48h"`, the wait ends at the deadline. The `timed_out` field of its result is true, and the `answer` field is empty.
- `beehest check workflow` and the run refuse a `timeout` of zero or below, because it would read as no deadline. For a wait with no deadline, leave the argument out.
- A dry run takes no real time at a `wait`. A wait with a `timeout` and no entry in the fixture ends at once with `timed_out` true. A wait with no `timeout` and no entry is refused, because a run would wait for ever.
- DBOS records the deadline of the wait. A run that stops and resumes after the deadline times out at once. A run that resumes before it waits for the time left.
- If a wait timed out and the run failed, `beehest resume` reopens the wait at its deadline step when only takes that found no message lie between the deadline step and the take that timed out. That means the wait counted nothing. It records a new deadline and waits its whole `timeout` again. This holds for a plain wait, for a wait with people and no voice, and for a wait with choices and no answer.
- A wait that timed out before a step that finished stays as it is. A resume replays its `timed_out` result, so the finished step does not run again. For a wait of `main`, the undos and `finish` do not count as such a step, so a run that failed because of the timeout asks again. For a wait of `finish`, the later steps of `finish` count.
- A wait that counted a voice, and a wait with reminders, record a step between the deadline and the take. `beehest resume` reopens such a wait at the take that timed out. The wait keeps its old deadline and times out again at once.
- An answer that arrives after the deadline and before the engine clears the question is kept for the next `wait` of the same run.

**Who answers.** A plain wait takes the first answer from anyone who can run `beehest answer` on the run. A wait can instead set these keywords:

| Keyword | Meaning |
|---|---|
| `to = ["ana", "bo"]` | The people the wait asks. |
| `quorum = 2` | The number of them that must answer. The default is 1. |
| `choices = ["yes", "no"]` | The closed set of answers. |
| `schema = {"type": "integer"}` | A JSON Schema that each answer must fit. The text of an answer fits when the text read as one JSON document fits, or when the JSON string of the text fits. |
| `remind = [0.5, 0.9]` | Only with `to` and `timeout`. Shares of the window, each above 0 and below 1, from the smallest to the largest, with no share twice. |
| `holds = "12"` | Only with `to`, `choices` or `schema`. The tracker id of an item. The wait sets the status `hold` of that item once it is open and takes an answer, as the step `item_status:<name>-hold`. A replay reads the step back and sets the status once. |
| `via = 12` | The number of the pull request or issue whose conversation comments answer the wait. A wait with `to` needs `via`, and a wait with `via` needs `to`. See "Answers from the forge". |

**The code of a choice.** For a wait with `choices`, `beehest status` and `status --json` show a code for each choice, such as `2-kfmt`: the number of the choice and four consonants made from the question and its choices in their order. `beehest answer <item> 2-kfmt` gives that choice, and the text after the code is the reason, which goes to the agent as `--note` does. A reason and `--note` together are refused. A question with choices refuses a code of another question. A question with no choices reads a code as plain text. The same question with the same choices has the same codes, also in another item or a later pass, so a late code picks in that question too. The status list shows no code for a wait with `via`. `status --json` has its codes in `codes`.

**The number of a choice.** For a wait with `choices`, `beehest answer <item> 2` gives the second choice of the list. A text that is a choice stands for itself, also when it is a number. The command prints the choice that it sent.

**A note with an answer.** `--note <text>` gives the agent a condition or a reason. The run stores the answer and the note as a message before it takes the answer, and the next agent step of the run that may edit reads it, as with `beehest say`. A run that takes no message refuses the note and the answer.

A wait with `to` and `via` takes no answer from `beehest answer`. See "Answers from the forge" below. A new start refuses a file with `to` and no `via`. Only an open run of a build before `via` still has such a wait, and a person answers it with `beehest answer <item> --as ana <text>`. The command refuses these, and the refusal lists what is allowed:

- A name that `to` does not list.
- A missing name when `to` is set.
- A name when the wait sets no `to`.
- A text that is not in `choices`.
- A text that does not fit `schema`. `beehest answer` shows the first misfit and sends nothing. The run drops a voice that fails the schema, as it drops a voice outside `choices`.

For an answer from the inbox, the engine does not prove the name. It keeps no key store, so anyone who can run `beehest answer` on the run can give any listed name. A wait with `via` proves the name from the forge, as the next section says.

**Answers from the forge.** A wait with `to` and `via` counts an answer only when the engine read it from the forge. The answer is a conversation comment on the item that `via` names, and these rules hold:

- The login of the author is in `to`. The engine compares the two with no regard for case, and the answer is recorded under the name that `to` lists.
- The comment has an id above the open mark. The wait records the newest comment of the item in the step `wait:mark` when it opens, so a comment that exists before the wait never counts.
- The trimmed text of the comment fits `choices` and `schema`. A comment of a listed login that does not fit is ignored.
- The wait ignores the inbox. `beehest answer` and an inbox message of the answer topic count for nothing, and `beehest answer` refuses the run with the item and the people to use.
- The result field `verified` holds, for each counted name, the `login` that the forge gave, the `comment` id and the `via` item.
- A second comment of a listed person with a higher id replaces the first. An edited comment keeps its id, so the text that the wait counted stays. A comment that is deleted after the wait counted it stays counted.
- The text of a counted comment passes the redactor before it enters the record.

The wait refuses these before it opens, with no step recorded after `wait:mark`: a `to` that lists the login that beehest posts as, because a comment of beehest could then answer for a person; a project with no forge; and a forge that cannot name that login, such as an installation token of a GitHub App. `beehest check workflow` refuses the pair rule and a wait with `to` in a project with no forge. The run refuses the pair rule too.

The proof is as strong as the forge account of each person. The engine reads the login, and one account that two people share is one name. A run that recorded its wait before the keyword `via` existed keeps the inbox, and a file that sets `via` for it is refused with the text "start the item again".

The wait reads the comments on a schedule that costs few calls. The first read comes 60 seconds after the wait opens. Each later gap is twice the one before, up to 900 seconds. That is 7 reads in the first hour and 4 reads in each hour after. Each read is one durable sleep and one recorded step, `wait:poll`. A read that fails records the failure and leaves the wait open. A wait with no `timeout` adds two durable rows for each read, for ever. Reminders use the time of the read, so a reminder is as late as one gap.

`beehest status` shows the deadline of the wait from its ask event, `answer by`, and not the wake time of the sleep. The wait opens with these steps: `DBOS.patch-wait-people-by-forge`, `wait:id`, `wait:mark`, the ask event, the hold, `wait:notify`, `wait:deadline` (with a `timeout`), and then for each read `DBOS.sleep` and `wait:poll`. A reminder is a `wait:remind-N` step as before.

**Where answers arrive.** An answer is a message of the reserved topic `beehest.answer` on the inbox of the run, the same inbox that `recv` reads. A `wait` takes the oldest answer of its own. An answer that comes while a `recv` waits for another topic stays on the inbox until a `wait` takes it. A wait with no `to` ignores an answer that names a wait.

**Retry an answer.** Add `--key <key>` to `beehest answer`. The key is the idempotency key of the message. If the run already got an answer with that key, the command sends nothing again. The key of an answer and the key of `beehest send` are separate: the same text on both sends both messages. With no key, each answer gets a new one.

**Counting.**

- Each answer is one recorded message, and the wait counts distinct names. A second answer of one person replaces the first and counts once.
- The wait ends when the count reaches the quorum.
- The `answer` field is the text that completed the quorum. The `answers` field is a dict of every counted answer by name (an empty dict for a plain wait).
- With `timeout`, a quorum that was not reached gives `timed_out` true, an empty `answer`, and the `answers` received so far.
- A vote that arrives after the quorum or the deadline, before the run clears the wait, is accepted and not counted.
- A restart replays each recorded answer and reads the deadline from one recorded step, so the count is the same.
- If a wait with `via` failed at a read and counted nothing and sent no reminder, `beehest resume` reopens it at its deadline step and records a new deadline.
- If a wait with `via` timed out and the run failed at a later step, `beehest resume` replays the recorded wait. The result is `timed_out` again at once, and the wait reads no comment, so a comment written after the deadline never counts. To ask again, start the item with `beehest run`.
- A record from before `answers` existed reads it as an empty dict.

**Reminders.** When a share of `remind` falls due, the engine records one step (`wait:remind-1`, `wait:remind-2`). It moves the sent count and the next moment in the same ask event that people read with `beehest status`. A wake that comes late sends each owed reminder once, in order, before the wait ends on its deadline. A restart repeats none, because each look at the clock is a recorded step.

**Checks.** `beehest check workflow` refuses:

- An empty or repeated `to` or `choices`.
- A quorum below 1.
- A quorum above the number of names, where `to` is a literal.
- `to` with no `via`, and `via` with no `to`.
- A wait with `to` in a project that has no forge.

`beehest check workflow` and the run refuse:

- `remind` with no `timeout` or no `to`.
- A share outside the range, out of order or twice.

`beehest status` shows the people, how many of the quorum answered and who, the choices and the schema.

#### Answer many waits: `beehest answer --all`

`beehest answer --all <text>` reads the same list as `beehest status` and picks every run that is open and shows a question. The command keeps no state of its own.

These flags narrow the list. A run must fit every flag that is set.

| Flag | Meaning |
|---|---|
| `--project` | The project. |
| `--question` | A text that the question holds. |
| `--items` | A comma-separated list of item ids. |

For each picked run, the command makes the same call as `beehest answer <item> <text>` (with `--as` when given). So each answer is the same recorded message, and each refusal rule holds for each run: a wrong name, a text outside `choices`, a stranded run or a run that ended.

- The command prints one line for each run: `<item>	answered`, `<item>	refused: <reason>` or `<item>	not known: <reason>`. For a wait with `choices`, the line ends with a tab and the choice that the command sent.
- A refusal does not stop the other runs.
- Each run has a limit of two minutes of its own. A run that reaches it is `not known`, and the command goes on with the next run. Ctrl-C ends the whole command.
- All runs get the answer under one key. A key counts within its run, so two runs never share a message by it. If a run is `not known`, the error gives the `--items` and the `--key` that repeat the command. Put them directly after `beehest answer`, so no run gets the answer twice.
- The exit code is 0 when every picked run took the answer. It is 1 when a run refused, when a run is `not known`, or when no run waits.
- The command refuses a selector flag without `--all`, and `--all` with no text.

### Claim beat

#### The key of the claim

The claim and the record of the claim step are two writes to two stores. A process can stop between them. One such stop is normal: `beehest run` of a round ends after its pass, while the next pass takes the claim of the round. The claim is then held, the step has no record, and the next engine runs the step again.

So the owner of the claim is known before the take. The start of a run records a random key in its input, and the owner token is a hash of that key and the run id. The repeated step makes the same token, finds its own claim and renews the lease. A claim of any other owner is refused as before.

A run that fails before its work starts gives the claim back, and never the worktree: it made none. A cancel in the claim step finds the claim in the same way, because it can make the token from the input of the run. An engine that lost the run, or its database, gives nothing back: the engine that continues the run has the same claim.

#### The claim of a resume

A resume takes the claim before it changes the run, also when the run never had one. So one resume at a time holds the item. The claim step of a run that has the claim of its resume makes no take. It records that claim, and the first renewal proves it.

The owner token of a resume is a hash of the key of the run, the time of the end that the resume takes back, the state folder, the run id and the id of the last cancel of the run.

- The same command again has the same token, unless a cancel came between. So a resume that stopped, or that got no answer from the tracker, goes on with its own claim when you run it again.
- A resume from another state folder or another machine has another token, and it is refused.
- If you resume a run on one machine and its engine runs on another, that engine does not find the token of the resume, so the run ends, and you can resume it again after the lease ends, 5 minutes later at most.
- The run ends at another time after each resume, so each end gives a new token.
- Each cancel writes a new random id on the run, and the id stays when the give-back clears the cancel mark. So a resume after a cancel has another token than each resume before it. A give-back that comes late or twice never releases the claim of the later resume.

The resume saves the token in the state folder before the take, so `beehest cancel` can give back the claim of a resume that stopped. If the tracker refuses the take, the resume puts the earlier token back. Until the run is open again, the resume renews the claim every 2 seconds.

A stopped resume that nobody runs again holds the item until its lease ends, for 5 minutes at most.

#### The tick

A tick runs every 2 seconds in each running `beehest run` process. Each tick reads only the runs that the process executes, then renews each claim that the process holds.

Each renewal has its own timeout of 30 seconds, and never more than the time left before the engine stops trusting the claim. So a hung tracker call delays no other claim.

#### The lease and the time of trust

The lease lasts 5 minutes. The engine stops trusting a claim 2 seconds (one tick) before the lease can end: 4 minutes 58 seconds after the start of the last good renewal.

- For a claim that the run took, the start is the start of the take. A take of a claim that the run holds already renews its lease first.
- A run that continues or resumes did not make the take, so it needs one good renewal before its first step.

The engine counts the time on the monotonic clock and on the wall clock, and it uses the longer count. The monotonic clock stops while the machine sleeps, and the lease in the tracker does not. The engine never compares `lease_expires_at` with the clock, so the only error it can make is to stop early.

Two things end the trust:

- At each good renewal, the engine arms a timer for that time. The timer fires whatever a renewal in flight does.
- Each tick also checks the time, because a timer cannot see a sleep of the machine.

A sleep of the machine does not end the trust at once. If the wall time since the last good renewal reaches the limit while the monotonic time does not, the claim is unverified. The store row can still name this engine. The engine then makes one renewal, under its normal limit, before it passes a write or starts an agent. The first tick, the first read of the claim or the timer makes it, and all three make the same renewal.

- If the renewal works, the claim stays. The stamp of the renewal keeps both readings, so the claim is trusted for a whole limit from the renewal.
- If the tracker says that another engine holds the claim, the claim goes. The reason is "after a wake, another engine holds the claim".
- If the renewal fails or times out, the claim goes at once, because the lease can already have ended. The reason is "after a wake, the claim renewal failed".

A process that ran for the whole limit with no good renewal did not sleep. That claim goes with no renewal, as before: a tracker call that hangs, or a tick that did not run.

#### Failed renewals and loss

A renewal that fails or times out does not lose the claim before that time. The next tick tries again, and a renewal that works moves the time forward.

If the first renewal of a run that continues or resumes fails, the run tries it again every 2 seconds. It stops when one works, when the tracker says the claim is gone, or when the time of trust has passed.

The claim is lost when the time passes. It is lost at once when the tracker says that another holder has the row or that no claim row exists. Then the run records the reason, the engine cancels the run, and the claim ends its context. The run ends with an error that names the reason. It does not release a claim it lost.

When the work of the lost run has ended, the engine cancels each gate that the run queued, with its build job, before the run ends. It is the cancel that `beehest cancel` makes: a gate in the queue never starts, and a gate that runs stops on this machine or on its build host within about 2 seconds. If the store refuses the cancel, the engine tries again until the store takes it, and the run stays open until then. A gate that a person holds stays held. A stop of the engine is no loss, so it cancels no gate.

The cancel is the recorded step `DBOS.cancelWorkflows` of the run, after each step that the run recorded before. DBOS makes the cancel, the record and the check that this engine still owns the run in one transaction. So an engine that wakes after another engine continued the run cancels nothing, and the gate of the other engine goes on. If the engine stops after the cancel and before the run ends, the next engine ends the run as lost and replays no step.

`beehest resume` reads the gates from that step, puts each one that is still canceled back in its queue, and drops the step. So the run waits for the same gate, and no finished step runs again.

After a loss by time, the old session still holds the row until its lease ends. Until then, `beehest resume <item>` refuses with code 3, which is up to 5 minutes. Run it again after that time.

#### The claim context

Each claim a run holds has one context, and every agent of that run starts under it. The context is the only way a lost claim stops an agent. It ends when the engine stops trusting the claim, and when the run ends.

- If the end comes before an agent starts, the start finds the context done and starts no process.
- If the end comes after, the end of the context kills the process group of the agent.

No check sits between the claim and the start, so no loss can fall between them. The context belongs to one run, so the loss of a run never touches the agent of another run of the same item.

With `agents.reap_leftovers` true, the agent also runs in its own systemd user scope on Linux, and the scope dies with the end of the run, so a process that left the process group with `setsid` dies too. With the setting false, and on a host where no scope starts, only the process group dies, with each group that a child of a member leads and the groups below these.

#### The check in the phase

A phase asks, by the id of the run that queued it, whether that run holds a trusted claim now. A trusted claim is not lost, not past the time on either clock, and has one good renewal when the run did not make the take. The claim of another run on the same item does not count.

The phase asks before it renders its prompt. The prompt is keyed by the run id, so the prompt of a lost run never replaces the prompt of a new run.

`beehest resume` does not put a canceled merge or `command` job back on its queue. It drops the steps that the cancel failed and leaves the job canceled. The run reopens the job when the run waits for it, after the earlier call of the job ended. At that point the run has its item place and its claim. So no job holds a place in a queue while its run waits for that place, and the job replays what it recorded: a command job waits for the host job that it submitted. A canceled job keeps its place while its program stops, and after 30 seconds the terminal of the engine says so. If a program that the engine itself waits for still runs after five minutes, no job starts beside it: the next job that would take its place ends with an error that names the job to stop. A job on a build host is the exception: it frees its slot after `host.stop_limit`, and its program can run on beside the next job. A run that waits to reopen the canceled job ends the same way after five minutes. After you stop the program, `beehest resume` runs the job that ended with this error again. A merge or a `command` job that ended in error goes back to its queue with its run, and it waits for that run to take the claim again. It waits while the run is open. When the run is not open yet, it waits for 3 seconds, and longer while the claim that the resume took is less than 5 minutes old. After that, a merge, a `command` job or a phase whose run ended stops. So no second `beehest run` can reclaim the item while the first run still works on it. A gate does not wait for the claim, so it can start before its run. A resume reopens no phase: the run queues a new one when it holds its claim (see [A call that runs again](#a-call-that-runs-again)).

#### The check before a write

A write that the engine makes for an item happens only while the run that ordered it holds a trusted claim. The writes are a pull request comment, the opening of a pull request, a push, the ready mark of a hand-off, the tracker writes (create, status and comment), a merge, and the start of the program of a `command` or a `write` step. A program can write to the forge, so its start counts as a write. Each write reads the claim once, at the call, and runs under a context that the loss of the claim ends. The read checks the wall clock as well as the monotonic clock. After a sleep of the machine, the read makes one renewal before it decides: the write passes if the store row still names this engine, and it is refused if another engine holds the row or the renewal fails. Two callers make this read. An item run makes it for each of its writes, through one write handle for the run. A child that a run queued (the merge of a member, or the host job of a command with a slot class) makes it when its call starts. The child names the run and its item in its input, and it waits for that run, as a phase does, when `beehest resume` reopens the child before the run. A child that names no run is refused. The writes that reduce what a lost run exposes run with no claim: the return of a pull request to draft, the disarm of a queued merge, the notice to the owner, and the release of the claim. The undo of a `write` step runs only while the context of the run is live. After a loss that a renewal found, it does not run. After a lease that lapsed before any renewal noticed, it runs with no claim. A gate makes no write for the item, so its start reads no claim. The loss of the claim cancels it (see [Failed renewals and loss](#failed-renewals-and-loss)). A program that is already running when the claim is lost, and that ignores the end of its context, can still write until the lease ends.

A `command` call with a `host` reads the claim when it submits its job. The wait for the job reads no claim. The job goes on when its run loses the claim, so the wait goes on too, and the call stores the end of the job. A cancel ends the wait and leaves the job, and `beehest resume` waits for that job. A merge or a `command` job that the claim check refused did not run, and `beehest resume` runs it. A gate that ended with an error and no result runs again too (see "A gate that gave no result" in [the gate](gate.md)). One case is different: a run that took the refusal as a value (`failure = "return"`) and finished other work after it keeps the value. A resume that went back to such a job would run the finished work again. This holds for a failed run and for a canceled run. The undos and `finish` are no such work for a job of `main`: when `main` fails, the run records the step `DBOS.patch-main failed` before them. A refusal that ended `main` runs again, also when `finish` finished commands after it. A refusal that `finish` took as a value stays when `finish` finished a command after it. If you repair `main` with `--on-this-file`, it no longer fails and no undo ran, the run reads that step and goes on with the recorded steps of `finish`. A repaired `main` that adds a step does not fit a history in which `finish` recorded one, and no repaired `main` fits a history in which an undo ran.

### Process control

#### The file `agents.pgid`

Each process group of an agent run is a row in the file `agents.pgid` in the state folder (mode 0600). The agent leads one group, and each server that the run starts for its CLI leads one of its own. The runner reports each of them as soon as it runs, before a server listens. A row holds the group ID, the start time of its leader, the name of the systemd user scope that holds the leader, and the item and the project of the agent. The name is empty when the leader runs in no scope. The row stays until the agent run returns, also when the run of its item was canceled before. The engine tests whether a scope starts before it names one, so a row names no scope on a Linux host where none starts.

The process group of a command and of a gate that run on this machine has a row too. The row names the scope of a command, a program gate or a project gate that runs in one. With `agents.reap_leftovers` true on Linux, a command and a gate run in a scope, with the sandbox on or off, so a child that left the process group dies when the command ends, times out or is canceled, and at the next start after a crash. The name is empty on macOS. The row names no item. It leaves the file when the program ends. A scope that cannot stop gets a hard kill of its control group, and the output of the gate then ends in a comment that starts with `# beehest:`. A scope with no control group below the user manager holds no process, so that stop is no failure.

A group dies when its phase ends, times out or is canceled, when its run loses the claim, and when `beehest run` shuts down. The file does not carry the kill of a lost claim: the context of the claim does, and the cancel of the gate for a gate. The file serves the next start after a crash.

The kill of a group also ends each group that a child of a member leads, such as the group of `timeout` in a gate step, and the groups below these. Beehest stops the group first, so that it starts nothing more. Then it kills the groups below it until the process table shows no live process in them, for about 5 seconds at most. Each of these groups is stopped before it is killed, so that it starts no other group. A group that has a running group below it is killed after that one, because its end would hide whose child the lower group is. Then it kills the group. If the process table cannot be read, only the group itself dies, and each group that the kill stopped before. If the looks did not show the end of the job, because a process still moved after about 2 seconds or `ps` gave no answer, the kill looks again after its last signal, also when that signal failed, inside the same 5 seconds. That last look signals nothing. At the stop of an agent step or a command step, at shutdown and at the next start, the log names each process that still runs in those groups, or says that no look was possible. The usage read writes the same line.

At shutdown, `beehest run` kills the group of each recorded row when the start time still matches the live leader, then stops its scope, all rows at the same time, then empties the file. The group goes first and the rows do not wait for each other, because `systemctl` can hang. On Linux, the start time comes from `/proc` and the boot ID, so it needs no `ps`. On macOS it comes from `ps`, and that read ends after 2 seconds. If the start time cannot be read, that kill skips the group, because nothing proves that it is still the group of the agent. A scope that cannot stop is logged, and the shutdown goes on. The row of that scope stays in the file, so the next start tries the stop again. The row of a leader also stays when the kill gives no proof of its end: the kill left a process or could not look, or the start time cannot be read while a process has the ID.

#### After a crash

DBOS does not kill child processes, so a crash leaves them. At the next start, `beehest run` takes each recorded row in turn: it kills the group whose start time still matches the live process, then stops the scope of the row. A scope has a name that no other process has, so the stop needs no start time. A scope that is not loaded is no failure. A scope that cannot stop is logged, and the start goes on. A reused process ID has a different start time, and the check leaves it alone. A group whose leader is gone stays too, because its ID alone does not prove it, and its row leaves the file. So on macOS, and on Linux with `agents.reap_leftovers` false or with no systemd user session, a tool keeps running, with its port, when its CLI or its server ended between the crash and the next start. The log names each group that stays and still has a process, so you can look at it and stop it. The row of a leader stays when the start gives no proof of its end. Before an agent step of the item of that row starts, the engine reads the start time again. While the leader runs, or its start time cannot be read, the step waits as it does for another agent of the item, and beehest stops nothing without the proof. When the leader ended or another program has its ID, the step starts. A row with no scope name gets the group kill only. The row of a process follows its start by some milliseconds, so a crash between the two leaves a process that no row names.

#### Cancel from another process

On each tick, the process also stops the agents of each run that is now canceled, then releases its worktree and claim. This is how a `cancel` from another process takes effect.

The release waits while an agent lives that can use the worktree: an agent that the engine runs for the canceled run, an agent of the item that did not stop, and an agent that an earlier engine left. While it waits, the engine renews the claim, the cancel mark stays, and the terminal names the process to stop. The release follows when that process ends. A `cancel` with no engine reads `agents.pgid`: if a process of the item runs, it keeps the worktree and the claim, and the next `beehest run` stops that process if it can, then gives them back. The claim gets one more lease there. Only a running engine renews it after that, so the claim ends after five minutes if no `beehest run` follows. A new run of the item on a running `beehest run` waits for an agent that still stops before it takes the claim, for at most the stop limit of five minutes. A command that the claim refuses meanwhile names the process too. If the named process is not the agent and the item stays held, stop `beehest run`, delete the line of that process from `agents.pgid`, and start `beehest run` again.

A run whose work ends, with an error or without one, waits for the same agents before it gives back its worktree and its claim. One way to get there is a step that fails at the stop limit while its agent still runs. beehest renews the claim while it waits, and names the process on the terminal. The run stays open until the agent ends, so a new run of the item joins it, and a `resume` is refused. A `cancel` ends this wait, and the release then waits as above. A loss of the claim ends it too, because the run then has nothing to give back. A stop of `beehest run` gives nothing back. The next start replays the run and looks again. A run that beehest gave up after its restart limit does not wait: it gives its claim back at once, also when an agent of it still runs. Its worktree stays.

`beehest status` names the process for each run that waits for an agent, canceled or open, and `beehest status --json` shows it as `held_agent`. An open run shows it only when beehest knows the process number and could record it.

The release runs beside the tick, so a slow tracker delays no renewal and no scan. Every release call has a timeout (30 seconds).

#### Cancel marks

`beehest cancel` sets the attribute `cancel` on the run before it cancels the run. The attribute holds the item, the project and the claim token of the run. The release clears it. The same write sets the attribute `cancel_id` to a new random text, which stays on the run.

- If an engine stops before it finishes the release, the mark stays on the row, and the next `beehest run` gives the item back when it starts. The mark outlives the executor because the store holds it, not a file.
- A mark on a run that is no longer cancelled, or whose item has a newer run, is dropped. On a tick, the mark of a run that is still open stays, because the cancel may still come.
- SQLite cannot filter runs by attribute. Postgres can, but beehest does not use the filter, so both stores give the same answer. A tick lists the cancelled runs and reads the attribute of each row. A start also lists the open runs, to drop the marks of resumed runs.
- The mark notes that its release waited for an agent. Such a mark is not dropped when the item has a newer run: its claim token still goes back.
- A mark that cannot be read is logged and skipped. The other marks still give back.
- The list of a tick only names the runs to look at. A give-back first takes its place for the run, so no other give-back of the run is under way, and then reads the run again. It does nothing when the mark is gone or is the mark of a later cancel. A give-back clears its mark before it leaves its place, so an old list starts no second release. If the engine stops between the release and the clear, its next start gives the run back again. If the clear fails, the next tick does so.
- A give-back decides who uses the worktree after its git checks and before the removal, under the lock of the project clone. It keeps the worktree of an item that has a newer run, of a run that was resumed, and of a run that holds the mark of a later cancel. A move of an open run (`--on-this-build`, `--on-this-file`) cancels and reopens it in one step and every reader sees the run open, so its worktree stays too. The log names the reason. A run that starts or resumes is open in the store before it takes the same lock to find or make its worktree. So a resume before that decision keeps its worktree, and a resume after it waits for the removal and makes the worktree again from its branch. A fork places its worktree before its run is in the store, so this order does not cover a fork. If the runs cannot be read, the give-back keeps the worktree, the claim and the mark.
- All the marks of one start share one release timeout.

### Lost steps

#### Start marks

DBOS records a step when it ends, so a step that is lost in the middle leaves no record. The phase writes its own start mark, the step `agent/start<n>`, before it starts the agent. A recovered phase finds the marks of the earlier starts. Each earlier start that has no end was lost.

A recovered phase is one that the engine lost. A phase that failed or was canceled is never opened again, so its marks reach no later start. A cancel followed by `beehest resume` is not a loss.

#### A call that runs again

A phase that failed or was canceled stays as it ended. `beehest resume` rewinds the run to the step that started the phase, and the run starts the `agent()` call again as a new phase.

One case needs two resumes. A cancel can arrive after a phase failed and before the run read the failure. The run is then canceled, and a resume of a canceled run does not rewind. So the first `beehest resume` starts no agent: the run reads the failure and fails. The second `beehest resume` starts the agent.

- The new phase takes the settings of the call as the workflow file has them now, looks at the caps and starts clean.
- The first phase of a call has the id that DBOS gives to a child: the run id and the step number. The next ones add `-again2`, `-again3` and so on, an ending that no run id has. The run reads the store to find the first id with no failed or canceled phase. The id is recorded with the child, so a replay joins the same phase.
- The run queues the phase itself, so the phase holds a login only while its run works. If the resume queued the phase, a run that waits for a place could hold the login that the runs before it need, and the round would hang.
- On Postgres, a write of the run by another connection, such as the end of a cancel, undoes the whole rewind. DBOS returns that error, so `beehest resume` runs the rewind again, 10 times at most. Before each new rewind it reads the run again, and it refuses when another process resumed, finished, closed or ended the run meanwhile.
- Each phase keeps its cost, its log and its session. The cost of the run counts each phase once.
- `beehest status` shows the runner and the model of the last phase of the call. A cost that no agent reported is free only when the phase that ran it names a free model.
- A delete of the run deletes all its phases.

#### A call whose output was refused

A call whose last try left a refused output ends the run. The output file is missing or fails its check, the commit message is refused, or the agent CLI refused the edits. Each `beehest resume` then gives the call one new try. The records of the earlier tries stay, and the new try starts after them. It corrects a refused file as described below. After refused edits, it starts a new agent. The prompt, the model and the settings of the new try are the ones that the workflow has now. A session that resumes gets the correction text and not the prompt.

#### The try that corrects a refused file

A refused file costs the correction of the file and not the work again. This holds for each next try of `output_tries` and for the try that `beehest resume` adds.

- The try goes on with the session of the refused run. Its prompt gives the reason, which is the text that the error shows.
- The prompt does not say that the work is done, because beehest does not know it. It asks the agent to read the work tree and the file, to correct the file only if the work is complete, and to complete the work if it is not.
- If the run named no session, or the session cannot resume, a new agent gets the prompt of the step with the reason after it.
- A move to another login starts a new agent, because the session stays with its CLI.
- A reason longer than 2000 characters is cut, and ends with `(cut)`.
- Refused edits end the corrections. The try that a resume adds after them is a new agent with the prompt of the step.
- The refused file stays for the correction, if it is a regular file with a content and within the size limit. Else the engine makes a new empty file.
- The checks of the step do not change: the pin, the sandbox, `edits` and the scope compare with the start of the call.
- Each run counts in each cap. The record of the refused run holds its session, so a CLI that reports the total of a session is not counted twice.
- A provider limit or a lost engine during the correction keeps the reason beside its own text.
- The output `skills` lists the skills of all tries.
- The log gets one line for each refused file, with the step, the try and the reason. `beehest status` shows the number of the try as `try`.

#### A finished call in a resume

A resume can go back to a step before a call that finished, for example to the start of an item that failed. The run then walks through that call again. The call keeps its result, its commit and its cost, and starts no agent.

- **What the resume keeps.** Before the rewind, `beehest resume` copies the records that the rewind drops to the attribute `agent_ended` of the run. It holds one entry for each agent run: the step that recorded its end, the record, the record of the commit, and a mark when the call gets a new try. Every agent run of a call is there: the accepted one, the refused ones and the ones that a provider limit stopped.
- **How a call finds its agent runs.** Two walks can give a call another step number and another number in its name, because a resume can skip a call before it. So the call finds its agent runs by its place in the workflow files. The place is the chain of the file positions that led to the call, the `name` of the call, and the count of the calls with that chain and that name so far. The input of the agent run records the place when the agent starts, and no resume changes it. The call takes its runs in the order in which it had them. `beehest status` thus counts the cost of each try, and a mark for a new try works after the numbers moved.
- **Only the same question gets the old answer.** The call takes its finished agent run only when it asks the same: the prompt, the model, the session, the data, the start commit, the outputs and `edits`. The note after a provider limit comes from the kept record, so the walk asks the same again. A changed prompt or model starts a new agent. That agent run then holds the cost of the runs that it replaces.
- **Each agent run counts once.** When a walk leaves out a call, a later agent run of its number can take over the cost of its agent runs. If a later resume reaches the call again and keeps those runs, their cost counts for the call and no longer for the later step.
- **A call that the new walk does not reach** can leave the cost that `beehest status` shows. The caps still count it, because they read the ledger.
- **A call in a loop.** The rounds of a loop have one position, so only their order tells them apart. If a resume skips a round and two rounds ask the same, a round can take the result of another round. The engine cannot see this, so `beehest status` marks each step in a loop whose result a resume kept (`loop_note`). To avoid the case, give each round its own `name`, and it keeps its own result. With its own data, a round never takes the result of another round, but it can start a new agent.
- **A call that moved in a changed workflow file** starts a new agent, which costs again. This happens when you resume with `--on-this-file` and the edit of the workflow file, or of a file that it loads, changed the line or the column of the call, of a function call that leads to it, or put it into a loop. `flow.log` says so when the agent starts: `the workflow file changed, and no earlier agent run is at the place of this step in the file`. A comment line above the call moves it too. An edit below the call moves nothing. A call that now stands at the position of another call, with the same name and the same question, takes the result of that call.
- **A run of a version that recorded no place** does not move to this build when it holds an agent step. `beehest resume <item> --on-this-build` refuses it, names the agent module and says to start the item again.
- **The output file of a walked call is empty.** The call returns the outputs from its record.
- **A fork copies the attribute.** Each entry names the run whose resume wrote it, so a fork that starts at a finished call runs that call again.

The resume goes back no further than it must. For a child item that failed, it goes back to the step after the last agent call that finished before the run read the failure of the child. The calls before that step are not walked at all, so a changed prompt starts no new agent for them. This is no guard for the cost: a run that read the failure before its agent calls walks them, and the cost is right there too.

If a wait left the child open (`on_timeout = "return"`), the run finished other work after it, and no later `gather` or `first_of` took the end of the child, a later failure of that child sends the run back to no step. The run opens the child again where it replays the `spawn`.

#### The loss record

The engine renews the lease of the claim on the item at each tick. When a run continues in a new engine, the engine reads the last renewal of that lease from the claim store before its own first renewal. The loss is the time from the start mark to that renewal. The engine keeps no file for this.

The phase records the loss in the step `agent/lost<n>`, a recorded step in the record of the run. It logs "the agent step was lost" with the item, the start time and the run time.

- If the store holds no claim lease for the item, the run time is unknown. The note, the record and the log say so, and no time is made up.
- The cause is always "the process ended with no record". The agent was a child of the engine that died, and nothing it left shows an exit status or a signal.

#### The saved session

The agent step saves the session id of the agent while the agent runs. The tap of the output gives each new id to the engine at the line that holds it, which is the `init` line, before any tool call. The engine writes the id as the DBOS event `session` of the phase, with `SetEvent` from the context of the agent step. That write takes no step id, so the step count stays the same. A saver goroutine does the write, and the tap only gives it the newest id, so a slow write never stops the reading of the output. While the store is down, DBOS retries the write until the step ends: the agent runs on, and the idle timer still sees its output. The step waits for the saver before it records its output, so the event comes first. A saved id adds the line "saved the session of the agent" with the item and the session to `flow.log`. A refused write logs a warning and the run goes on. No side file holds the id.

The `agent/lost<n>` step reads the event of the phase with the context of the engine, because DBOS refuses a read of an event inside a step. The record holds the id as `session`, so a second replay resumes the same session. A new phase holds no event, so a rerun after `beehest resume` starts a fresh session.

The record also holds `diff_stat`: the output of `git diff --stat --stat-count=50 <start commit>` in the item folder. The start commit is the head that the render step of the call read. The summary covers the commits of the lost agent and its edits to tracked files, for any history of the folder (amend, rebase, reset). A plain folder has no start commit and no summary.

The render step also writes the start commit to the per-worktree ref `refs/worktree/beehest/call-start` of the item folder. Git keeps a per-worktree ref in the admin folder of that worktree, so `git worktree remove` and `git worktree prune` delete it with the worktree. The engine reads the diff only when the folder holds the ref at the start commit. A missing ref, or a ref at another commit, means that the folder is not the one that the call started in: it was made again or removed, or someone removed the mark. The record then holds no summary. The ref also keeps the start commit reachable, so `git gc` does not remove it. Only the note uses the summary. If the engine cannot find the folder or read the diff, the step logs a warning with the reason, the note says that the engine could not read the summary, and the session still resumes. A failed read of the event fails the step.

For a call with `edits = False`, the engine reads the tracked files that differ from HEAD, each with its content and mode, just before the agent CLI starts. That is after the module fill, so a write of the fill is part of the start. The read is the `start_tracked` field of the phase output. After the call, the engine reads the same list again and compares the two, not the files with HEAD. A tracked file that already differed from HEAD at the start is a violation only when the call changed it further or changed it back, and a moved HEAD is always a violation. The check writes no ref and no stash. The read happens once for the call, at its first start. A later output try and a rerun after a provider limit carry the record in the phase input, as they carry the start head, and read the folder no more. A resume of a lost start in the same phase reads the record that the lost start saved as the event `start_tracked`, as the session id is saved. If the read fails, the engine logs it and compares the call with HEAD, because a call with no record is better checked against HEAD than not checked. A dirty start can then give a false violation, and never a missed one.

#### Resume or start again

When the loss record holds a session, the agents layer decides once, before the start, whether the session can resume. It cannot resume when the CLI of the runner has no resume option, or when the transcript file of the session is missing (a moved worktree, a cleaned login folder, another login). Codex finds its file by the session id under the folder `sessions` of the login folder, in whatever dated folder holds it. A session that can resume starts with `--resume <id>` and a short prompt: the engine stopped after N minutes, continue the step, the brief and the output file are earlier in the session. The phase output records `resumed`. The saved session wins over the `resume` keyword of the call.

The rerun after a provider limit uses the same decision. The phase input of the rerun holds `limited`: the session of the limit record, the note of the limit and the prompt of the resumed session (the limit of the login stopped you, it has reset, continue the step). The note of the limit says that the limit of the login stopped the step, then holds the same diff summary and the same request to read `git status` and `git diff` as the note of a lost step. Each rerun of a try starts from the input of the try, so two limits in a row give one note. If the rerun itself is lost after it named a session, that newer session wins. If it is lost before it named one, the note of the loss goes into the prompt and the rerun resumes the limited session. After `beehest resume` of a rerun that failed, the new phase holds the same `limited`, so it resumes the limited session again. A run that recorded an agent step under an earlier agent module does not move to this build: `resume --on-this-build` refuses it, as it refuses any run that recorded a step of a module whose version changed. Start such an item again.

A session that cannot resume, and a loss before the agent named a session, start the agent again with the prompt and the note. Codex resumes a lost run when a rollout file with the session id exists. Gemini names a session file by time, and the adapter returns a path that no file holds, so a lost Gemini run starts again with the note. OpenCode keeps every session in one database, so the check asks OpenCode with its export command, and it resumes a lost run when the exit code is 0. A start that the CLI refuses at run time fails the step as any failed run does.

#### The note in the prompt

The note is one paragraph after the prompt. It says:

- that the step ran before,
- how many minutes it ran before the loss, or that the time is unknown,
- that the work tree may hold its edits, or, for a folder with no start mark at the start commit, that the work tree is not the one that the step started in and the edits of the step can be lost,
- the diff summary in a fenced block, that the engine found no change to tracked files since the step started, or that the engine could not read the summary. The note makes the first two claims only for a folder that holds the start mark at the start commit. With no start commit (a plain folder), it says that the engine cannot say what the step changed. For a folder with no such mark, it claims nothing about the changes,
- that the agent must read `git status` and `git diff` first.

The text is the same for every workflow. It is in the record of the step `agent/lost<n>`, so a replay uses the same prompt. A first start gets no note.

### Release

#### The release steps

The release steps run on every exit of the item except a cancel, while the claim is still held. Ctrl-C is not an exit: the run stays open.

The worktree step removes the worktree only when all of these are true:

- The tree is clean.
- `git ls-remote --heads` lists a branch tip. It reads the address of the project in the push repository, never the remote that the clone config names.
- HEAD equals that tip.

In every other case the tree stays, and the log says why. One timeout covers all the git calls. The claim release runs last.

### Status, resume and cancel

#### Run states and stranded runs

Each run pins the build version that started it. `beehest status` lists every run with its state: running, queued, done, stopped, failed or cancelled. Each line of the list starts with the run id.

- A run that a `stop_on_rc` code ended is `stopped`, and the line names the step and the code.
- A run that another version started shows as stranded and names that version. Every command except `beehest run` and `beehest serve` refuses to change a stranded run, and the refusal names `beehest resume <item> --on-this-build`. `beehest run` and `beehest serve` move an open run of another build when the modules agree, as the next section says.
- A stranded run holds no place that a run of this build needs. The limits of the queues of items, agent steps, gates and build jobs count only the runs that the engine executes itself, and the engine leaves a stranded run out of its counts of slots and logins. No engine changes a stranded run at its start. The run stays open: the build that started it can finish it, and `beehest resume <item> --on-this-build` moves it. Add `--on-this-file` when the workflow file or a library file has changed since the run started. A lease that a stranded run took stays taken until the run ends or moves. This build refuses to cancel it; the build that started it can.
- The work of a stranded run can still use a host or a login. A build job that the old version started on a host can still run there, so for a time the host can run more jobs than its limit. If the old engine still works, its agents run beside the new ones, so a login can have more agents than its limit. The new version never starts the runs of the old engine a second time.

#### Where the build version comes from

`beehest version` and `beehest --version` print the build version, and each run pins the same value. A build picks it in this order, and the first match wins:

1. A release build gets the version from the linker flag (`-X main.version`). The value is used as it is.
2. A source build uses the module version that the Go toolchain stamps into the binary. `go install` of a tag gives `v1.2.3`, and a build in a clone gives a pseudo-version. The leading `v` is dropped and each `+` becomes `-`, so `v1.2.3` prints `1.2.3` as a release does, and the value holds no `+`. The stored `<build>+<modules>` string then splits at its last `+` without a guess.
3. If the toolchain stamps no version (`(devel)`), the build uses the commit from `vcs.revision`: `dev-` and the first 12 characters, with `-dirty` added when `vcs.modified` is `true`.
4. With no build information or no commit (for example `-buildvcs=false`), the version is `dev`.

A rebuild at another commit is another build. An open run that the old build started shows as stranded in `beehest status`. A dirty tree keeps one version across edits, and a build with no commit keeps `dev`. These effects follow:

- `beehest answer`, `beehest cancel`, `beehest say` and `beehest send` refuse until `beehest resume <item> --on-this-build` moves the run. `beehest run` and `beehest serve` move it when the module versions agree.
- An open pass of a round that another build started is refused, and the refusal names `beehest round restart`. That command cancels the open pass and also cancels every open item run of the round that another build started. It leaves the runs of this build open.
- A run that waits for its debounce window under another build is refused. `beehest cancel <item>` of that build ends it, and then the start works.
- A join (`beehest run` that hands the item to a live `beehest serve`) refuses when its build differs from the build of the live `beehest serve`, in both directions: an older `beehest serve` with a newer client, and a newer `beehest serve` with an older client. The message says to restart `beehest serve`. `beehest answer` and `beehest cancel` make no such check. Two builds at one commit, or two builds with no commit, agree.

#### Join of an open run of another build

`beehest run <item>` and `beehest serve` join the open run of an item. When that run is stored under another build, they compare the module versions, as `beehest resume <item> --on-this-build` does, and not the whole build string. A new release with the same module versions needs no command: the run moves and the call joins it.

- The move is the one of `--on-this-build`: the same checks, the same cancel and the same restamp of the run and its phases.
- If a module that the run used has another version here, the call refuses and names the module, as the table below does. If the claim lease of the run has not ended, the call refuses and names the holder.
- A run of another project is refused as before.

#### `beehest resume <item> --on-this-build`

DBOS recovers only the runs of its own application version. So this command uses the DBOS rewind with the version of this build.

- The run keeps its id and its finished steps.
- A run that is open is cancelled first, because DBOS rewinds only a run that ended.
- Every child run and gate of the run that is open, failed or cancelled moves with it. A phase that failed or was cancelled keeps its build, and the call runs again as a new phase on this build.

The command refuses in these cases:

| Case | The refusal |
|---|---|
| The claim lease of the run in the store has not ended, because the build that holds the run still renews it. | Names the holder and when the lease ends. |
| The workflow file or a pinned file changed since the run started. | Names the file, names `--on-this-build --on-this-file` as the way to keep the finished steps, says that an agent call whose line or column moved runs again and costs again, and counts the `command` calls whose script is not known, which are not pinned. A script outside the repository that starts with `#!` is a pinned file. |
| The run recorded a step of a step module whose version differs from the version in this build. The application version ends in one version for each module, such as `+core23.agent22.tracker6.forge23.land18.gate12.host1.round11.inbox1`. The kind at the start of each step name (`gate:g#1`) names the module of that step. A module that the run recorded no step of may differ. | Names the module and both versions, and says to start the item again. |
| The run recorded a step that this build does not record. The steps of the engine (the claim, the worktree, a step that DBOS records) are recorded by every build. A kind that only an older build recorded keeps its module in the table: `merge:<label>#<n>` of the single merge (land), `scope-check:<label>#<n>` (round) and the `watch` read of the owner merge wait (core). The replay cannot reach such a step, so the move fails closed, even when the stored list equals the list of this build. | Names the step and the module of the older build, or says that no module records it, and says to start the item again. |
| The version of the inbox module differs from the version in this build, or the build that started the run has no inbox module. The build that started the run holds its messages, so every run uses the module. The check runs before the cancel, so nothing changes. | Names the run and both versions, and says to finish the run on the build that started it, or to end it there and start the item again on this one. |
| The version of the forge module differs from the version in this build. The version of the forge module covers the step `origin`, which reads who wrote the item at the start of every run, so every run uses the module, even a run that an older build recorded with no such step. | Names the forge versions and the step `origin`, and says to finish the run on the build that started it or to start the item again. |
| The run is a run of a round item, and the version of the round module differs from the version in this build. The version of the round module covers the step that makes the worktree at the start of every round item, so every round run uses the module, even a run that an older build recorded with no such step. | Names the step that makes the worktree, and says to finish the run on the build that started it or to start the item again. |
| The run was recorded under an older single version of the steps (the `+star<N>` part of the stored version), other than `star30`. Its recorded steps have another format, so it is not moved. | Names both versions and says to start the item again. |

A stored version that ends in `+star30` stands for every module but the inbox module at version 1. A run of such a build has its messages in the store of DBOS, so it does not move. A change to the recorded steps of one builtin bumps the version of its module and no other module, so a run that never used that module still moves. The first build with module versions has a new application version, so an open run of an older build moves only with this command.

#### `beehest resume <item> --on-this-file`

A run replays the files that it pinned when it started. This command puts the run on the files as they are now, and keeps the finished steps. But an agent call whose line or column moved runs again and costs again, also when only a comment above it moved it. The same move as `--on-this-build` does the work: under `probe.lock` it cancels an open run, writes the pin, and rewinds the run and the gates that the cancel reached. The pin comes after the cancel, so a cancel that fails leaves no pin on a run that did not move. A pin that cannot be written leaves the run canceled, and the error names the command to run again.

- The pin is the attribute `pin` of the DBOS row of the run. It holds the path and the SHA-256 of each file. The attribute is written with the merge option, so the attribute `move` stays. A reader takes the pin from the attribute and falls back to the input of the run when the attribute is not set. The run writes the pin on a child when it opens the child again.
- The engine opens the files of the run with that pin at each start and each replay, and a child that `spawn` starts copies the pin that is in force.
- DBOS checks the name of each recorded step at replay. A replay that meets another name raises `UnexpectedStep` before the step body runs, so no step runs on a history that does not fit the file. The engine does not write a replay check of its own.
- A change after the step that the run reached finds no recorded step to differ from, so the run goes on.
- A replay mismatch ends the run as failed. The engine gives the error of DBOS a text for the user and keeps the error of DBOS as its cause. The run runs no undo of its recorded writes, no `finish` function and no release step. A step recorded after the mismatch would stand in the way of the next replay. The claim and the worktree go back without a step, as a cancel gives them back.
- A replay can also end before it reaches the last recorded step. A plain `beehest resume` over a changed file does this: the hash check refuses the file before the first recorded step of the script replays. At the end of a replayed run, the engine reads the recorded steps. If a step other than the removal of the worktree follows the step that the replay reached, the run ends as failed with no release step, and only its claim goes back. The worktree stays, because the next resume of the run goes on in it. So `--on-this-file` can take the claim after a `resume` and a `run` that failed.
- A resume writes the note `resume` on the run before the rewind, and it writes no item run below it. The note holds the number of the resume, and the children that the raise of a `gather` or a move canceled. The run opens an ended child again where it starts the child, and where `gather` and `first_of` read the end of a child that this run started. So a child that the file no longer starts stays as it ended.
- The run opens a child that failed, and a child that a raise or a move canceled. A plain resume leaves a child that the user canceled. A child that is done keeps its result.
- Before the run opens a child, it writes the stamp `opened` on the child. The stamp holds the run, the number of the resume, the completion time of the end that the run takes back, and whether the open is a move. A stop between the stamp and the rewind leaves that completion time, so the replay or the next resume does the rewind, as a move when the stamp says so. A child that failed again has a later completion time, so the replay leaves it.
- The run holds `probe.lock` while it opens a child, and first reads that it is still open itself, so no child opens under a canceled run. If another run holds the claim of the child, the run waits without the lock and tries again until the lease of a dead holder has ended. The status then names the item, from the stamp.
- A run can hold a recorded end of a child that is not the end that the child has now, for example after the user resumed the child alone. The next resume compares the two: the outcome in the record of `gather` or `first_of`, and the error of a gate that gave no result. If they differ, the run goes back to the start of the child and reads its result again. The child can be done, canceled or open. A record that still holds moves nothing, so the steps after it keep their results. A child that is open on another build does not count, because no engine of this build runs it.
- A run that ended is refused while a live engine runs an item run below it: that child reads the old file, and it can end after the command read its state. The command looks before it writes the pin and again after it. The second look can refuse when the pin is already stored, so a repeat on the same file looks again. With no live engine, an open child reads the changed file against its old pin and is refused, and the run then opens it again with the new pin.
- A run can also fail outside a step, such as at a `fail` of the script. Then its last records are the removal of the worktree and the release of the claim. A resume of a failed run drops them, also after a `beehest cancel` of that run, because the resume holds a claim of its own: the release runs again for that claim, and a changed file can add steps in their place.
- A run of another build is refused with the text of `--on-this-build`. With both flags, one cancel and one rewind do both. A file that did not change since the run started is no error: a run that ended resumes as `beehest resume` does, and an open run is reopened with no pin written.
- The refusals are those of `--on-this-build`, except that the pin check is replaced by a read of the file now: a file that cannot be read stops the command before the cancel.

#### Change a builtin that old runs replay

A run replays its recorded steps, so a change to the steps of a builtin breaks every run that already passed it. The rules for a contributor:

1. If the change adds, removes or reorders the recorded steps of a builtin, put it behind `dbos.Patch(ctx, "<name>")` and keep the old code in the false branch. Do not raise the module version. `Patch` works with `EnablePatching` set to false, as the DBOS rules require.
2. Call `Patch` from the body of the builtin, before its first step. Never call it in a step closure: a call with the workflow context inside a step closure passes the guard of DBOS and makes two steps share one step id.
3. The old code and the new code must be safe in one run, because a run that has not reached the builtin takes the new code.
4. Raise the module version only for a retirement (a builtin or step kind that no build records), or a change to the input or the output of a step that a replay reads again.
5. Add one replay test for each patch, in the shape of `internal/flow/patch_test.go`: the old build starts a run and the new build finishes it. A builtin that starts a child workflow has its own test in that shape.
6. Keep the old branch while any run that predates the patch can replay: an open run, and a failed or cancelled run that `beehest resume` can rewind, because the rewind keeps the steps before the failed one. Retention deletes only finished runs, so a failed or cancelled run stays, and with `agents.retention_days = 0` every run stays. Delete the old branch and call `dbos.DeprecatePatch` only when no such run is left. `DeprecatePatch` records no marker, so a run that survives fails with an unexpected step.

A patch adds a step named `DBOS.patch-<name>` to each run that calls the builtin. It is a step of the engine, so the move of a run to another build never refuses it. The per-run view of `beehest status` folds it into the call. The dry run lists it as a row, as it lists the other `DBOS.` rows. Every golden step list shows the marker, and a test refuses a change to a step sequence that has no marker. A second test keeps a digest of the golden lists for each set of module versions in `internal/flow/goldenbump_test.go`: a changed list under the same module versions breaks it. A bump adds a new digest. A developer can still rewrite the digest of the current versions, but the diff shows that.

#### Progress notes on a run line

A line of the list also shows these facts when the run has them. Each is a tab-separated note after the state.

| Note | Meaning |
|---|---|
| `spent $S of $C` | The cost so far against `agents.max_run_budget_usd`: the sum of the `cost_usd` of the read steps, of the limited runs, and of the failed runs in the stream `failed_runs`, which a resume keeps. The run cap checks the same sum plus the cost of each step that a stop or a crash ended and that has not ended since; the note `stopped at the run cap` shows that full sum. `spent $S` when no cap is set. |
| `stopped at the <scope> cap $C, spent $S` | A cap holds an agent step of the open run back. The scope is `run`, `tree` or `week`. The step waits until the cap is raised and beehest restarts. |
| `waits for the <kind> limit <window> of login <login> until <time>` | A provider limit holds an agent step of the open run. The step runs again after that time. |
| `waits for the claim of item <id>` | The resumed run opens the run of that item again, and another run holds the claim of the item. The run goes on when it has the claim. |
| `now <step>` | The step that an open run is in, with `(try <n>)` after it when beehest refused the output file of the step. A run that asks a question shows the question in place of the step and, when the `wait` has a `timeout`, `answer by <time>`. |
| `waits for a message on topic <topic> until <time>` | The open run is in a `recv` call. The time is the end of the wait, with the time left, as for `answer by`. |
| `waits for the agent output of run <run> until <time>` | The open run is in a `stream` call that reads that child run. The time is the end of the wait, with the time left. |
| `gate pass at <head>` or `gate fail at <head>` | The result of the newest gate that gave one, and the head it judged. A gate that ended with an error gives no result, so the result of an earlier gate stays. The step list shows that gate as `failed`. |
| `gate running` or `gate queued` | The newest gate has no result yet. It runs, or it waits for its turn on a queue. The result of an earlier gate does not show then. |
| `scope check off: the project has no forge` | The run could not fix a scope because its project has no forge, so no merge of the run checks for a new closing issue. |
| `check <steps>: a resume kept the result, which can be the one of another round of the loop` | These agent steps are in a loop, and a resume kept their results. The `loop_note` of each step says what to do. |
| The latest label, such as `review 3/24` | The `label` of the latest agent call that has one. The review loop of the remediation example labels its reviews with the count against `rounds * (MAX_INNER + 1)` and its fixes with the count against `rounds * MAX_INNER`. |

Every value is read from the step records, the events and the options of the client. The store has no table for it. The deadline of a `wait` with a `timeout` is the output of the step `wait:deadline`, which the wait records before its first take. Status shows it only while the question is open.

`beehest status <run id> --json` carries the same figures as these fields:

- `spent` (`cost_usd`, `cost_estimated`, `cost_unknown`)
- `cap_usd`
- `cap_stop` and `limit_wait`, while a cap or a provider limit holds a step
- `usage_wait` (`login`, `window`, `use_percent`, `limit_percent`, `resets_at`), while the run waits for a login with room under the usage caps. The run has no `now` then.
- `claim_wait`: the item whose claim the run waits for. It is left out for a run that waits for no claim.
- `loop_steps`: the agent steps in a loop whose result a resume kept. It is left out when there is none.
- `now`
- `deadline`
- `receiving`: the topic that an open run waits on in a `recv` call. It is left out for a run that waits in no `recv`.
- `streaming`: the id of the child run that an open run waits on in a `stream` call. It is left out for a run that waits in no `stream`.
- `gate` (`passed`, `head`), or `gate` (`state`) with `running` or `queued` while the newest gate has no result. `passed` is left out then.
- `label`: the latest label of the run
- `cost_usd` on each agent step
- `host_losses`, the number of `<call>/host-loss` steps in the item runs of the tree of the run, from its root. Only the view of one run reads the tree for it, and it is left out at 0. See "The host loss fields" in [workflow-files.md](workflow-files.md).

#### The rest of a run line

The line of a run ends with its item and project (`item <id> of <project>`).

The line of a run that waits shows:

- The question.
- The people it asks, how many of the quorum answered and who, for example `asks ana, bo, 1 of 2 answered (ana); choices 1-kfmt yes | 2-kfmt no; next reminder <time> (1 of 2 sent)`. The last part shows only while a reminder is left.
- The deadline with the time left (`answer by <time>, 1h30m left`). The time left counts down from the deadline that the `wait` recorded, against the clock of the command. A deadline in the past shows `deadline passed`. A wait that names people shows its deadline like a plain wait.

A finished run shows the fields of its result: `sent back to draft`, `ended`, `merge` or `stopped at <step> rc <n>`.

#### `beehest status --json`

`beehest status --json` prints one JSON object with the same data.

- The `runs` array has one object for each run.
- `schedules`, `days`, `agents_concurrency` (the limit of the agents queue, only with `agents.concurrency = "adaptive"`), `hosts` (one object for each build host that a project declares, with `name`, `provider`, `state`, `verdict`, `read_at`, `load`, `cores`, `memory_pressure`, `disk_free_bytes`, `waiting`, `slots`, `drain` for a drained host, `whole_host` for a job that has or wants the host alone, `waits` for the jobs that wait, and, for a host that did not answer, `error`; see [hosts.md](hosts.md)), `poll` and `poll_not_scheduled` hold the sections that follow the runs. A section with no content is left out.

The fields of a run are `id`, `state`, `version`, `stranded`, `older_steps`, `item`, `project`, `question`, `asked` (`from`, `quorum`, `choices`, `codes`, `schema`, `heard`, `reminders`, `reminded`, `next_remind`), `others`, `kept` (the folder that a fresh run of a round item moved the kept worktree to, see [workflow-files.md](workflow-files.md)), `sent_back`, `closed`, `merge`, `lost_job` (`job`, `host`, `since`, `limit`, while an open run asks the owner about a lost gate job; see [hosts.md](hosts.md)), `stopped` (`step`, `rc`, `output`, raw and in full, with no redaction), `given_up` (for a run that the engine gave up after its restart limit: that it stopped for good and why, and, for the latest run of its item, the command that goes on with it), `held_agent` (`process`, `unproved` when the start time of the process cannot be read, for a run that waits for an agent before it gives back its item), the progress fields above, and `time_left_seconds` (negative after the deadline).

The time left drops the part of a unit that is not complete: 59m59s shows `59m left`.

The fields `stranded`, `older_steps`, `spent` and `cap_usd` are always present, so a script tells false or zero from absent. A field that is absent has its own meaning, and the array leaves it out:

- A text field with no text.
- `asked` for a wait that names no one.
- `stopped` for a run that no stop ended.
- `gate` for a run that ran no gate.
- `deadline` and `time_left_seconds` for a run with no timed wait.

The view reads only the recorded events, the step records and the item store of the client. It adds no state and no recorded step, so a replay is the same.

#### The figures of each day

After the schedules, the view shows the figures of each local day from the last `--days` days (default 7, the current day included). The day is the local day of the clock of the command.

A day shows the runs that started, the runs that ended as done, failed or canceled, and the spend of those runs with the estimate and unknown marks of the run total.

- A run that spans midnight counts as started on its start day and as ended on its end day.
- The spend of a run counts once: on the day it ended, or on the day it started while the run is open.
- A run that started before the window counts only on the day it ended, if that day is in the window.
- A run that started before the window and is still open is not read, so its spend so far is not in the window.
- A run that a store wrote before the completion time existed (DBOS migration 36) has no completion time, so it counts only by its start.
- A run that failed and then ended as done after `beehest resume` counts once, as done, on its last end day.
- A stopped result counts as done.
- A day with no run is left out, and a window with no run shows no section.

The JSON object holds the same figures in `days`: one object for each day with `day`, `started`, `done`, `failed`, `canceled` and `spent`.

The figures come from the run records that DBOS keeps (the creation time, the completion time and the status) and from the `spent` of the step records and of the stream `failed_runs` of each run. The read lists only the runs that started or ended since the start of the window.

#### `beehest status <run id>`: the steps of one run

`beehest status <run id>` lists the steps of one run, one line each, in the order the run recorded them. The command reads the step listing of the workflow library from the state folder, decodes the stored outputs, and copies nothing. A builtin call is one line, however many records it left.

A line shows the step name, the start time, the duration and the outcome: done, failed or running. A gate that waits for its turn shows queued. A step that the run did not finish takes the state of the run, so it can also show cancelled or stopped.

The line then shows the fields that decide the flow, when the step has them:

- `exit_code`
- the fields of a slot class: a command call in a slot class whose module declares a line shows the fields that the module reads from the output of the call, after `exit_code`, in the order that the module declares them, as `name=value`. A text with a space is quoted. A zero count prints as `0`. The module `mutation` declares the class `mutation` with the fields `applied`, `killed`, `lived` and `timed_out`: the four numbers of the counts line of a whole mutation log, in this order. A cut log, and a log with no counts line (not applicable, no candidate), show none. See "The mutation step of `examples/remediation/`" in workflow-files.md and "The step contract" in packages.md.
- `label`: the free label of an agent step
- `login`: the runner that an agent step runs on. It is the runner that the call names with `runner`, or the login that the pool picked when the call names none. The line shows it while the step runs and after the step fails.
- `model`: the model that an agent step sets. The line shows it while the step runs and after the step fails. A step that sets no model shows none.
- `scope_off`: derived from the `pr_closing` step that `fix_scope` records, when its `forge` output is false (a project with no forge). The notes of the run show `scope check off: the project has no forge`.
- `stop`
- `verdict`
- `head`
- `try`: beehest refused the output file of the agent step, and this is the number of the try that corrects it. It is left out for a step with one try.
- `loop_note`: a resume kept the result of this agent step, and the step is in a loop. The text says how to check the result and how to run the step again with `beehest fork`. An ordinary resume shows it too, because the engine cannot tell the two cases apart.
- for a gate with a result, `gate=pass` or `gate=fail` with the status of each gate step

Each field is decoded into the type that the engine records for the step: the gate result, the command output, the phase output of an agent and the read of its outputs. The phase output is the output of the child workflow of the phase, found through the child id of the step record. A step whose recorded output does not decode keeps its state and shows `output_unreadable` (`"output_unreadable":true` in JSON).

A failed step shows its error. The last line is `run`: the state of the run (running, queued, done, failed or cancelled) and, for a failed run, its `error`, which the workflow library keeps for the run. A run that fails outside a step, for example by `fail()` in the workflow file, has no failed step, so this line holds the cause. The library keeps no error for a run that the engine gave up after its restart limit, so the `error` of that run says that it stopped for good and why, and, for the latest run of its item, names the command that goes on with it. The `error` text, on a step and on the run, is the raw recorded error and is not redacted. Only the progress lines are redacted.

- A run whose process was killed shows `running` until `beehest run` or `beehest resume` continues it.
- A step that runs shows as running with its elapsed time.
- A command records its row when it ends. While a command runs, the last line is `step in progress`, with the time since the last row.
- While the run waits for a spawned child, the last line is `step in progress` with no start time and no duration, and the field `waits_on` names the runs of the children that have not ended.
- A step with no recorded start or end shows an empty column. A duration is never shown for an end that is before its start.

`--json` prints one object for scripts. Its fields are `run`, `state`, `error` (left out when empty) and `steps`. Each step has `name`, `state` and, when it has them, `duration_seconds`, `waits_on`, `started`, `ended`, `error`, `exit_code`, `label`, `login`, `model`, `scope_off`, `stop`, `verdict`, `head`, `try`, `loop_note`, `passed`, `gate` (a list of `name` and `status`) and `fields`. `fields` is one object of the fields that the module of the slot class of the step gives, with the keys in the declared order and a zero count kept as `0`. For the class `mutation`, the counts `applied`, `killed`, `lived` and `timed_out` are keys of `fields` and not keys of the step. `fields` is left out for a step with no such fields.

#### `beehest status --item <item>`: the lanes of one item

`beehest status --item <item>` lists the lanes of one item across all its runs, oldest attempt first. It shows one line for each agent step, which is one row for each lane of the pull request of the item. A line is the run id, then the step line of the run view.

`--json` prints `item` and `lanes`, where each lane has `run` and the fields of a step. The view reads the run view of each run and keeps no table of its own.

The label of a lane is the `label` argument of the `agent` call. A label is free text. It shows in the status and never changes what the step does.

- A call with no `label` has an empty label.
- The review loop of the remediation example labels its calls with the round, for example `review 3/24` and `fix 2/18`, and `design` for its design step.
- The run status shows the latest label.
- A record that an older version wrote has no label.

#### `beehest status <run id or item> --follow`: the output of the agents

`beehest status <run id or item> --follow` prints the text and the tool calls of each agent phase of one run, in order, as they arrive. An item id names its newest run. The command ends when the run ends. On a run that ended, it prints the output of its phases again and ends. `--json` and `--item` do not combine with it, and it needs one run.

**The stream.** The phase writes each message text and each tool call of its agent to the DBOS stream `agent` of the phase workflow, from inside the agent step. The runner reads each output line once. The adapter reports the texts and the calls of the line (`Seen.Said`), the tap of the run gives them to the engine, and a goroutine of the step writes them in order, so a slow store never stops the reading of the agent output. A tool call reads `<tool>: <target>`, for example `Bash: ls`.

**The entry.** An entry holds `seq`, `try`, `kind` (`text` or `call`, or `told`, `held` or `cut` for [a message of a person](#talk-to-a-running-agent)) and `text`. The text passes the redactor before the write, so a token shaped like an Anthropic key is stored as `[redacted]`. The redactor of the engine also holds the value of each environment variable that the `env` builtin treats as a secret, and the value of `OTEL_EXPORTER_OTLP_HEADERS` and `OTEL_EXPORTER_OTLP_TRACES_HEADERS`. A name marks a secret when it ends in `_KEY`, `_PAT`, `_DSN` or `_AUTH`, is `PAT`, `AUTH` or `DSN`, holds `_PAT_` (as in `GH_PAT_OLD`), or holds `TOKEN`, `SECRET`, `PASSWORD` or `CREDENTIAL`. A value marks a secret when it holds `scheme://user:password@` with a password that is not empty, anywhere in the text. The engine redacts the whole value. The config has no field that marks a secret, so the name and the value decide. The redactor removes each value in plain, JSON-escaped and URL-escaped form, each line of a value of several lines, and the longest value first. A value shorter than 8 bytes stays in the output, and the engine logs a warning at start that names its variable. A secret in a variable that neither the name nor the value marks is not redacted. The tokens of the forge and agent logins are not passed to the redactor yet.

The engine builds the redactor once at start. These writers use it: the agent stream, the phase text and shell calls that the tap keeps, published and progress values, messages that `send`, `beehest send` and `beehest say` store, the question of a wait, the answer that `beehest answer` stores, the stdout and stderr of a `command`, step errors, the progress lines of the terminal and the log file. The client builds the same redactor from the same variables. The runner applies it to the output of the agent after the account token, before the tap reads it. `seq` counts the entries of the phase from 1.

**The output of a gate.** The engine removes the secrets from the report and from the output of each step before it records them, so the events, the comments, `beehest status` and the prompts of later agents get the redacted text. This also applies to the output of a gate program and to the note of a lost gate job. A size limit can cut the start of a secret away. A cut output therefore starts with no part of a token: the run of letters, digits, `_`, `=` and `-` at the cut goes, with the marks after it. A line with no such mark gives only the cut note. This also applies to the end of a log that the engine reads from a build host: a read of the full 16384 bytes starts with the cut note, and its first word goes. The record also removes an end of a secret of the run at the start of an output and of the line after a cut note, when 8 bytes or more of it are left.

The record still holds these:

- a secret that only a build host has and that has no known token shape
- a token that the program writes over two lines, or that two steps print one part each
- a secret in another encoding, such as base64
- a secret, or a part of one, that is shorter than 8 bytes
- a part of a secret that a program prints alone, such as the password of a database URL
- the end of a secret that is not at the start of an output or of the line after a cut note

The log file on a build host is not redacted. A record of an older build does not change.

**The cap.** A phase stores at most 4 MiB of text. The entry that passes the cap is replaced by one entry that says the stream was cut, and the phase stores nothing after it.

**A lost run.** A step that a lost run left is run again in the same phase. Its entries go under the next `try`, and the numbers go on. The follow prints a heading line for each phase and each new try. A replay returns the recorded output of the phase, never runs the agent step again, and so writes no entry.

**The terminal.** The follow drops each control character except the line break and the tab, and each format character, such as a bidi override. So the text of an agent cannot move the cursor, set the title of the window or hide a line.

**The read.** The client reads each phase of the run with the DBOS stream read, which ends when the phase is no longer open. A new phase of an open run is found by a look each second. The follow ends only when the run has ended, because a later phase can start after an earlier one ends. A run that waits for an answer keeps it open, so the follow prints one line, `-- waiting for an answer to: <question>`, once for each question. The stream stays in the state folder after the run, so `--follow` on an ended run prints it again. A write that fails is logged once. The agent goes on, and the stream holds the output before the failure and each entry about a message.

A workflow file has no reader of the stream. The `transcript` field of the agent result holds the text of a finished run.

#### Talk to a running agent

A person says something to the agent of an open run in two ways:

- In `beehest status <run id or item> --follow`, type a line and press Enter. Each line is one message, so a pasted text of several lines is several messages, in their order. Ctrl-C leaves the view, and the run goes on. If SIGINT was ignored when `beehest` started, the view names the `kill` command that leaves it. The view reads the keyboard only when its standard input is a terminal, the view is in the foreground of its shell and the run is open. In every other case it is read-only. A view that the shell moves to the background goes on, says that it reads the keyboard no more, and stays read-only.
- From any terminal, run `beehest say <item or run id> <text>`. It prints the id of the message. A second message with the same `--key` to the same run stores nothing.

**The store.** The message goes to the inbox of the run under the reserved topic `beehest.talk`, with its sender (`cli:<user>`), after the redactor. The limit is the one of `beehest send`. No builtin of a workflow file can write or read that topic. A run that ended refuses the message, and so does a run of another build.

**A run with no agent of its own.** A run that only starts other runs, such as a round, takes no message. The answer names its open runs, and says that the text was not sent.

**The delivery.** The agent step reads the topic about once a second with one read-only query, and consumes nothing. Claude Code takes the message during its run: the step starts it with `--input-format stream-json --replay-user-messages`, the prompt is the first line of its input, and each message is one more line. A first line names the sender, so a message that starts with `/` is text and no command. The CLI repeats the id of a message when the message enters the session, and that line is the proof that the agent got it.

**The end of the step.** Claude Code waits for more input after its result. So the engine looks once more for messages at the first result line, and then closes the input. A message that it writes there gets one more turn. After a result that reports an error or a cap the engine closes the input at once, and the messages wait.

**A late turn that fails.** A step whose work ended well stays a success. When the turn for a later message ends with an error, a cap or a time limit, the step keeps its first result and its first text, and the view says that the message has no complete answer. The cost of the turn counts. A cap or a time limit can stop the turn in the middle of an edit, so the work folder and the output file can hold a part of its work. The gate after the step checks the files. A `beehest cancel` during that turn still cancels the step.

**Other CLIs.** Codex, Gemini and OpenCode get the prompt once. A message that waits when their step starts goes into that prompt. If the server of OpenCode does not start, the step does not run, and the message waits for the next step. A later message waits for the next step that can take it, and the view says so.

**A step with `edits = False`** takes no message, so a person cannot sway an independent review. The message waits for the next step that edits.

**The record.** The stream of the phase gets one entry for each message: `told` when the agent has it, `held` when this step does not take it, with the reason. A `cut` entry follows a `told` entry when the late turn for the message did not end well. The text passes the redactor of the engine, and an entry is written even after another write to the stream failed. The entry holds the id, the sender, the time and the session. The follow prints them all, and after a run that ended it prints each message that no agent got. The builtin `stream` leaves these entries out.

**A lost run.** A message is stored once and stays in the inbox, so a restart loses none. A restarted step skips a message that its session holds already. A message that was written just before the engine died has no entry, so it is written again with the same id, and Claude Code drops the second copy. When the session is gone and a new one starts, the new session gets the message, because it never saw it. A replay runs no agent, so it sends nothing.

**A message is no answer.** A wait never reads the topic, and only `beehest answer` answers it. When a run waits, the view names that command.

#### Progress lines of `beehest run`

`beehest run` writes progress lines to the terminal and to `flow.log`:

- One line when a run starts: the run id, the workflow file and the item.
- Two lines for each builtin call of the workflow file: `<run id> step <name> started`, then `done in <time>`, `failed after <time>: <error>` or `stopped the item after <time>`. A step that the exit of beehest cuts gets no second line: the run stays open, and the next engine runs the step again.

A resumed run writes these lines again for the steps it replays from the record. The progress lines go to stderr, so stdout keeps the result lines.

#### The review poll in `beehest status`

When `agents.review_poll_minutes` is set, `beehest run` schedules a review poll. Each tick reads the open pull requests of every project with a forge, in read-only calls. The interval is at most 10080 minutes (one week). The search for replies looks back `agents.review_lookback_days` days, 3 by default and 365 at most. Under `beehest serve`, set `agents.review_poll_minutes` to 60.

`beehest status` lists each schedule of the store after the runs, with its last tick and whether it fires. The workflow library records the last tick, and beehest adds no record.

| Schedule line | Meaning |
|---|---|
| `no tick yet` | The schedule never fired. |
| `paused` | The schedule is paused. |
| `not firing, no engine runs` | No engine runs. A schedule fires only while an engine runs; the check is the engine lock that `beehest run` takes. |

The line shows no next due time. The library counts the first tick of a fixed delay from the launch of the engine, and beehest records no launch time. In JSON, the field `firing` is true while an engine runs and the schedule is not paused.

`beehest status` then ends with the newest poll that finished: its time and its rows for each project.

- A project that the poll could not read shows the cause.
- A project with no forge shows `<project>: no forge, not polled`.
- A poll that failed, was cancelled or gave up recovering shows `the review poll failed at <time>: <cause or status>`, so an older poll never shows as current.
- If `beehest run` cannot set the schedule, it logs the cause and goes on. `beehest status` shows `the review poll is not scheduled: <cause>`.
- When the interval is 0, `beehest status` shows the same line and names `agents.review_poll_minutes`.

#### `beehest cancel <item>`

`beehest cancel <item>` cancels the open run and the phases it started. The release of the worktree and the claim runs outside the cancelled workflow.

A run that `beehest fork` made reads the item runs of each run that it was forked from, as its resume does. So its cancel stops them, and `--on-this-file` is refused while one of them runs. A cancel leaves a child that another open run of the item started or copied the start of.

- If an engine runs, it does the release on its next tick, after the agent groups of the run are dead. This holds also for a run that the engine does not execute, such as a run that `beehest resume --on-this-build` moved to another build: the engine reads the cancel marks on each tick.
- If no engine runs, `beehest cancel` does the release itself.
- The cancel mark records the claim token that the run holds at the cancel. The release gives back that token. It removes the token file and clears the mark of the run only while they still name that token, under a lock on the owners folder that every write of a token file or a mark also takes. The attribute update has no compare, so the lock stays. A `beehest resume` that takes the item inside the release keeps its token, and the mark of a later cancel stays.
- A failed run is cancelled too, in one write of its attributes: the closed mark names the run and the time its failure completed, and every read of runs (the store view) reads a failed run with its own closed mark as cancelled. The store keeps the run failed, so the DBOS cancel needs no option for it and the dbos tools read the run as failed. No step runs and no workflow file is read, so a run that another build recorded, or whose workflow file changed, can be closed. The recorded error and steps stay. A failed child stays failed. A run that is resumed and fails again completes at another time, so the old mark no longer matches and the run reads as failed. A resume of a closed run runs the failed step again, as a resume of a failed run does. If the store refuses the write, the run stays failed and a second `beehest cancel` ends it. A done run has nothing to cancel, and a cancelled run with no open child has nothing to cancel.

#### `beehest gate hold <item>`, `beehest gate release <item>` and `beehest gate priority <item> <level>`

These commands change the place of a gate and stop a running gate for a person. The rules are in the Queues section of `gate.md`. Each command refuses an item with no open gate. `priority` takes P0, P1, P2 or P3 and refuses a gate that runs. `hold` refuses a gate that waits, a gate that is held and a gate on this machine. `release` refuses a gate that is not held.

#### `beehest resume <item>`

`resume` reopens the cancelled or the failed run. Then `beehest run <item>` continues it from the last finished step. The command says that the run is queued and names `beehest run <item> <project>`. A `beehest serve` of the same build that runs takes the queued run up by itself. The command then says so, and `beehest status` shows the result of the run. To reopen every failed run after an outage, see [Resume many runs](#resume-many-runs-beehest-resume---failed).

When the store refuses the record of a step, the step records its failure at once, under the same name at the next step id. The resume goes back to the first failed record, so the refused step runs again and no record after it stays. `beehest status <run id>` shows such a step as failed. A canceled run records no failure, and a step whose error DBOS has already recorded, also after its retries, records nothing more. If the store refuses the failure record too, the engine logs a warning. The records that DBOS writes itself (the start of a child run) are outside this rule.

`beehest resume <item>` first takes a fresh claim on the item, because the release of the old run gave the old claim back.

- If the claim is held, `resume` refuses and names the holder.
- When it holds the claim, `resume` reads the run again. If the state or the completion time changed since the first read, another command took the run on, for example a second resume whose run already ended. Then `resume` gives the claim back and refuses. The refusal names the state of the run now and the command that works. The two moves, the reopen of a child item and a run that failed before it had a claim use the same check.
- A cancelled run that left its claim gives it back at the next `beehest run`. So run that first, then run `resume` again.
- The run uses the fresh claim for its beat and its release.
- The token of the fresh claim is in `owners/<run id>` in the state folder. The file ends with the run: a release that works, or the deletion of the run by the retention, removes it.
- A run whose claim step never finished takes the claim at `resume` too. The step then records that claim and makes no take.

No engine renews the fresh claim between `beehest resume` and the next `beehest run`. So run the item within 5 minutes after the resume. When the lease of the fresh claim ends, any other `beehest run` can take the item.

#### Resume many runs: `beehest resume --failed`

After an outage, `beehest resume --failed` reopens each run that failed, with no item. It reads the store through the one store view and keeps no state of its own. A run that a move has canceled is not failed, so the list never meets it.

A run is picked when it is the newest run of its item (a later pass of a round counts) and its status is `ERROR` or `MAX_RECOVERY_ATTEMPTS_EXCEEDED`. A cancelled run is not picked: resume it by its item. The end time of a run is the time that `beehest status` shows: the completion time, or the last update when the run has no completion time. The command filters on that time, because a run that ended before the store recorded completion times has none.

These flags narrow the list. A run must fit every flag that is set.

| Flag | Meaning |
|---|---|
| `--since` | The earliest end time, inclusive. An RFC 3339 time, or a duration such as `6h` for that long ago. A time in the future is refused. |
| `--until` | The latest end time, inclusive. The same forms. A time before `--since` is refused. |
| `--project` | The project of the run. An empty value is refused. |
| `--limit` | At most this many runs, the ones that ended first. 0 sets no limit. A negative value is refused. |
| `--dry-run` | Print the runs and change nothing: no claim, no rewind. |
| `--on-this-build` | Move each run that another build started to this build, as `beehest resume <item> --on-this-build` does. |
| `--on-this-file` | Put each run on the workflow file as it is now, as `beehest resume <item> --on-this-file` does. |

Every flag except `--failed` needs `--failed`, and `--failed` takes no item.

For each picked run, in the order of the list (end time, then run id), the command makes the same call as `beehest resume <item>`. So each run takes its own fresh claim and keeps each refusal rule: a claim that another holder has, a run that another build started, a run that is no longer failed. The command does not use the DBOS bulk resume: that call cannot rewind a failed run and takes no claim.

- The command prints one line for each run: `<item>	<run id>	<end time>	<outcome>`. The outcome is `would resume` (dry run), `resumed`, `skipped: <reason>` or `refused: <reason>`.
- The run id of a `resumed` line is the run that the resume reopened. It is the newest attempt of the item when the resume read it, so it differs from the listed run when a new attempt started after the list. The end time of the listed run does not belong to that newer run, so the line shows `-` in its place.
- A run of another build whose lease has ended is a stalled run, and `--on-this-build` takes it over, so a run that another build resumed before the move read it is moved. A run that another process resumed after the list prints `skipped`. It does not count as a refusal. With `--on-this-build` the move reads the run again under `probe.lock`, and a run that another build changed since the move read it also prints `skipped`.
- A refusal does not stop the other runs.
- A failed run whose input cannot be read has no known item or project. The command does not list it. It prints `<run id>	not resumed: <reason>` on stderr, and the other runs resume.
- The last line counts the outcomes: `3 resumed, 1 skipped, 1 refused`.
- The exit code is 0 when no run refused and every input could be read. It is 1 when a run refused, when a run has an input that cannot be read, or when no failed run fits the filter. A dry run exits 1 when the list is empty or holds such a run.

After a crash, or after Ctrl-C of `beehest run`, the run stays open. `beehest run <item>` continues it without `resume`. A second Ctrl-C during the stop exits at once with code 130.

If the run has already ended when the stop begins, the next Ctrl-C exits at once with the exit code of the run: 0 for a finished run, 1 for a failed or stopped run. The line on stderr says the run had ended before the stop.

The shutdown of the engine and the start of a run do not overlap. The shutdown waits for a start in flight to hand its run to DBOS, and only then stops DBOS. A start that comes after the shutdown began stores no run and fails with `the engine has shut down`. DBOS v1.8.0 does not give this order itself: its wait for the open runs races with a direct `RunWorkflow`.

#### When `beehest run` starts a new run

`beehest run <item>` starts a new run only after a finished or a cancelled run. If the last run failed, `beehest run` refuses, names the step that failed, and tells the owner to run `beehest resume <item>`. If the resume refuses the run, because another build made it, the refusal names `beehest cancel <item>`: the cancel ends the failed run, and the next `beehest run` starts a new attempt.

A resume replays the recorded steps of the run. If the run failed in the workflow file on a recorded result, for example a missing skill call, the run fails again at the same point. To start a failed item again from the first step, run `beehest cancel <item>`, then `beehest run <item>`. `beehest cancel` ends a failed run (see below), so no resume comes first. To start again from a later step, or with other vars, fork the run (see below).

#### `beehest fork <run id> --from <step> [--vars <file>]`

A fork starts a new run of the item from a step of a run that ended: finished, failed or canceled. The old run does not change. The new run is the next attempt of the item (`item-<item>-r<k+1>`), so `beehest status`, `beehest cancel` and the next `beehest run` work on it. It waits in the `roots` queue. Run `beehest run <item>` to continue it. A `beehest serve` of the same build that runs takes it up by itself. The command then says so, and `beehest status` shows the result.

- The step is a call as `beehest status` shows it, such as `command:review#2`. The new run keeps the recorded outputs of every call before it and runs the call and every later call again. An unknown step is refused, and the error lists the steps of the run.
- DBOS `ForkWorkflow` copies the records before the step in one transaction. beehest writes no replay of its own. The new run reads the same input as the source run, so it runs the workflow file that the source run pinned.
- The new run takes the priority of the source run. A fork of a child that `spawn` queued with a priority waits at that priority in the `roots` queue, so it can start before runs that wait there at priority 0.
- `--vars` names a file that holds one JSON object. Each top-level key replaces the same key of the `vars` of the source run, and every other key stays. A key that names a fact of the project (`gate`, `repo` and the rest) is refused: a fork changes `vars` only.
- The overlay is stored as the attribute `fork:<new run id>` on the row of the source run, and the fork copies it to the new run in the same transaction that creates it. `facts()` merges the overlay of its own run over the recorded vars on every read, a replay included. The steps before the chosen step are recorded and do not run again, so the overlay reaches only the steps that run. A fork of a fork starts with the overlay of its parent, and the new `--vars` go over it.
- A workflow that takes another path on a changed var before the chosen step fails the replay with the unexpected-step error of DBOS. The old run stays unchanged.
- The fork takes a fresh claim on the item and saves its token under the new run id, as a resume does. A source run that has no recorded claim before the chosen step takes none: the new run claims by itself. A fork that fails gives the claim back.
- A fork refuses a run of another build, a pass run, a child run, and an item that has an open run: run `beehest cancel <item>` first. It reads the runs under `probe.lock` and through the one store view, so a move in flight ends first.
- The call that `--from` names can be a finished call or the call that the run failed in, as `beehest status` shows them. A run that failed before it recorded a step of the call has no such call to name.
- The worktree starts at the head that the copied steps recorded: the head after the last agent call before the step, else the commit that the worktree of a round item was made at, else the head that the first agent call found. A round item gets a detached worktree at that commit. Any other item gets the branch `<item>-r<k+1>` cut at that commit, so the branch of the old run keeps its commits. A fork refuses, and names the commit, when the clone does not hold it. It also refuses a tracker worktree with changes. Nothing is stored or claimed then. A round worktree with changes, or with commits that no remote branch holds and the head does not hold, moves to the kept folder as at a fresh run (see [workflow-files.md](workflow-files.md)), and the fork starts in a clean worktree at the head.
- A fork can push the branch that an earlier run of the item pushed. It replaces the tip of the branch only when a run of the item of the same project made each commit that the branch loses. Otherwise the branch stays as it is and the step fails. The error names the first commit that no run made, and the way on. A fork replaces no commit on the base branch of the project or on the base of the item.
- Each `push` step records the commits that its run made: the commits of the head that no branch of the remote held before the push, and that were written in the folder of the item. The author and the committer are `beehest`, or both are the git identity of the clone. In the second case the `HEAD` reflog of the folder must also show that git wrote this commit there, and that the work started there, because a person can use the same login. So a commit that the run took in from the branch or from a pull request is not one of them, and neither is a commit of another person that the run rebased, picked or amended, or a commit of a run that another person amended and that the run took in as it is. A commit of the run that the run rebased, or whose message the engine wrote again, is one of them. A push that itself takes away a commit that no run made records none, because its own commits can hold that work in another form, as after a squash. The workflow does not see this list.
- The commits that the branch loses are those of the tip that the new head does not hold. A commit that the base branch of the project or the base of the item holds on the remote does not count: it stays there.
- The read and the write are one act at the remote. The step fetches the branches of the remote and compares them. A `push` with no `expect` first makes a plain push, which git takes for a new branch or a fast forward. After a refusal it pushes again with a lease on the tip that it compared. If another commit reached the branch after the compare, git refuses that push and the commit stays.
- `beehest` keeps the branch when it cannot know who made a commit. A run that an older build recorded has no list of commits, so a fork replaces no commit that only such a run pushed. The same holds for a push that reached the remote and left no record of its commits, as after a crash, for a commit that a run pushed with a command of its own in place of `push`, for a commit from another folder, and for a commit from before the folder of the item was removed and made again: its reflog goes with the folder. If a person with the login of the clone amends a commit of a run, and a later run takes it in and then rebases, picks or amends it, the new commit counts as made by the run: it keeps the author and the author time of the first commit. A fork can then remove it. The version of the person stays in its pull request, but when it came from a branch that left the remote, no ref of the remote keeps it. `beehest` cannot tell a commit that a person makes by hand in the folder of the item, or an agent that writes the reflog itself, from the work of a run.
- A `push` step of a forked run with `expect` uses that commit as the lease, and the rule is the same: the push takes away only commits that a run of the item made. A branch that no earlier run pushed takes the lease as in a run that is no fork.
- The pull request of the branch follows the new head. `beehest` opens no second one, because the step that opens a pull request finds the open one on the branch first. A `push_tag` step has no such rule: git refuses to move a tag, so a fork cannot move a tag of an earlier run.
- Before the fork makes a run, it reads the branches of the remote. It warns for each branch that an earlier run pushed and whose tip no run of the item is recorded to have made, and names the way on. It does not look at the commits below the tip: the push does. The warning does not refuse the fork: the commits of the new run can hold that commit.
- The next `beehest run` of the item starts at the branch of the item in its clone, which the fork does not move. If the fork replaced the commit of that branch on the remote, a workflow that checks the branch, as the local example does, stops at its first step and names the branch.
- A fork stores the key `fork:<new run id>` on the row of the source run. A fork that fails removes it. Setting an attribute moves `updated_at` of the old row. Its status, output and `completed_at` stay as they were.
- The overlay reaches the run that the fork made and no run that this run spawns. A spawn child reads its own recorded facts.
- Two forks of one run at the same time make one run. The second fork finds the open run and is refused, and it takes no claim.

### The passes of a round

A round can run as a chain of short pass runs. Pass n of round k of a base is an item run of the round item `round/<base>` under the fixed id `round-<base>-r<k>-p<n>`. It claims, plays and releases the round item as any run of the item does. `beehest status`, `beehest steps`, the caps and the retention read it as an item run. `beehest fork` refuses it: fork the run of the round item.

A project with `vars.round.streams` starts each stream as the round item `stream/<name>/<base>`, and the project with none starts `round/<base>`. The base of both is the branch: its worktree, its children and its integration pull request use it. The round of a stream is keyed by `<name>:<base>` where a round is keyed by `<base>`, in the ledger rows and in the id of a pass, `round-<name>:<base>-r<k>-p<n>`, so two streams on one base keep two rounds, two chains of passes and two open runs. The example reads the stream from the field `stream` of the round item, empty for `round/<base>`, and refuses the form that the project does not use. `beehest round continue`, `restart` and `close` take `--stream <name>`.

In the example, a pass of a stream that does not merge writes nothing to the base. In place of the landing it hands each approved row to the merging stream, with the note on the pull request first and the label move last. The label takes the row out of the queue of the stream, so it is the commit point: a pass that ended between the two leaves the row in the queue, and the next pass finds the note at the approved head and moves the label. The merging stream takes the hand-off from the value of the last run of the item in the run store, and never from the label or the note, which another person can write. It starts only when the open pull request is the recorded one, of an own author, on the base of the round and at the recorded head. It then runs the review loop with its own gate, and no plan, implement or sweep step. A stop of that run ends the hand-off, because `run_read` gives no value of a stopped run: the next attempt takes the whole lane once the pull request is no draft.

- `round_pass(name)` reads, in one recorded step, the `round`, the pass `number` (`pass` is a word of the Starlark language, so the field has another name), the `id` of the run, the loop state that the pass before it carried (`held`, `seen`, `acked`, `posted`) and the open runs of the round (`runs`). The open runs are the `round_items` rows of the round in the state `running`. `gather` and `first_of` take each of them as a run of this pass, by its run id, so a pass waits for the children that an earlier pass spawned. The run of the round item itself is pass 0. With a `writer` entry in `credentials`, pass 0 fails on a base branch that lacks a rule of the merge ([trust](trust.md#the-ruleset)). A later run of the round item, as after `beehest round restart` on a new build, is pass 0 too, and reads the state that the last pass of the open round carried, so the round goes on from the record.
- `next_pass(held, seen, acked, posted, name)` writes the row of the next pass to the `passes` table of `ledger.db` (on Postgres, the schema `beehest`), in the state `running`, with the loop state, and returns its `id`. A run calls it once. The call records two steps. The step `next_pass:<name>#<n>.number` decides the round and the number of the pass, and the step `next_pass:<name>#<n>` writes the row of that slot. A replay of the call reads the slot from its record and writes the same row again, so a crash between the write of the row and its record queues no second pass.
- When the run ends with no error and after its release, the step `pass:end` marks a pass run `done` and starts the pass that `next_pass` wrote, as a run of its own and no child. DBOS keeps one run for one id, so a replay of the step or a second start of the same pass starts nothing. The same step first writes the build host of the chain into the row of the next pass: whether the chain launched it, and its cluster. A script cannot set it. `host_up` in a later pass answers from that row, and `host_teardown` stops the host only in the pass that ends the chain.
- The run of the round is the newest attempt of the round item, or a pass of the base that started after it. `beehest round close <base>` cancels that run, then marks every running pass of the round `cancelled` before it closes the round. `beehest round restart <base>` cancels that run when another build started it, and then marks every running pass of the round `cancelled`: the cancelled pass, and a pass that `next_pass` recorded and no run started. A restart is safe to run again: whether or not it cancelled the round run now, it cancels each open item run of the round that another build started, by its run id, and gives its row the state `cancelled`. A run that ended keeps its row, and a run of this build stays untouched. The reason: a pass adopts such a run from the ledger, so it is no child of the pass and the cancel of the pass does not reach it. A start of the round item, as `beehest round continue` or `beehest run round/<base>`, reads the run of the round the same way: it joins an open pass of this build, and it refuses an open pass of another build and names `beehest round restart <base>`, so one round never runs two chains of passes. `spawn` of the round item reads it the same way: it refuses an open pass, of this build or of another, and names the pass run. The queue read shows an open pass as `running`. `beehest answer` and `beehest send` to the round item reach the open pass of this build, and an open pass of another build gives the stranded error. `cancel`, `resume`, `status` and `follow` of the round item still read the newest attempt. `resume` refuses that attempt when a pass of the round started after it, because the pass is the run of the round. The error names the pass and the command that goes on. For an open pass of another build, that command is `beehest round restart <base>`. A start that refuses a failed attempt before such a pass names the pass in the same way, and does not name `resume`.
- `integration_pull` with no `pr` in a round item takes the integration pull request that the round recorded in `ledger.db` (on Postgres, the schema `beehest`). A round with none takes an open one only, because a merged one is of an earlier round on the branch, and opens one when there is none. The round records the number that the step returns, so a new round on the same base opens a new integration pull request.
- The cancel of a pass gives back the claim of the round item as the cancel of any run of the item does. A run of the round item that started after the pass supersedes it.

### One engine for each state folder and database

#### The engine lock

`beehest run` and `beehest serve` take an exclusive lock on `engine.lock` in the state folder and hold it until the command ends. `beehest serve` runs in the foreground until SIGINT, SIGHUP or SIGTERM. It starts no daemon and writes no pid file (see `docs/serve.md`). A SIGINT or SIGHUP that was ignored when `beehest` started, as under `nohup` or in the background of a script, stops neither command, and each program that `beehest` starts gets the default handling of both. A second engine on the same state folder (`beehest serve` or `beehest run`) refuses at once and tells the owner to wait or to run `beehest status`.

Only the engine that holds `engine.lock` writes into the state folder as an engine. It gives the lock up after its last writer has returned: each run, the work beside the runs, and each agent step, command, gate or merge that went on after the end of its run because it did not stop in time. A stop waits for them up to a limit. If work is left at the limit, the stop returns an error that names it and keeps the lock. On Postgres it keeps the lock of the database too, and it gives up both together. The lock goes when that work returns, or when the process ends, which follows at once in `beehest run` and `beehest serve`. Until then, the next engine refuses as it does beside a live engine.

On Postgres, `engine.lock` still guards the state folder of this machine. The engine also takes an advisory lock on the database, so one engine owns each database. A second engine on the same database refuses at once, even from another state folder or another machine, and says "another engine holds this database" with the host and no password. It tells the owner to stop that engine or to use another database.

Every command that opens the database makes or updates the tables of the workflow library. The library takes no lock between processes, so each command takes a second advisory lock for that step, and one command at a time does it. A command waits for its turn, and the server frees the lock of a command that dies. The server can go on with the index build of that command, so the next one also waits while an index of the library is built or dropped. A `VACUUM` or an `ANALYZE` does not make it wait. After some seconds a command that waits says so.

#### An engine that loses its lock on Postgres

The advisory lock belongs to one connection, and the server frees the lock when that connection ends. The engine sends nothing on that connection, and no time limit of the engine closes it. A second connection asks the server every second who holds the lock:

- **A session of this engine holds it.** The engine goes on. All sessions of one engine have the same `application_name`, and no other engine has it.
- **Nobody holds it.** The session that asks takes the lock with the same question, and the engine goes on. Its agents never stopped.
- **Another engine holds it.** The engine stops and ends its agents. The runs stay open. `beehest serve` and `beehest run` exit with code 1 and name the reason. The other engine resumes the runs when it starts, but the files of a step are in the state folder of the engine that began it. A run whose agent was at work can so end with an error on the other engine, as after each move of open runs to another state folder.
- **No answer comes for 75 seconds.** The engine stops in the same way, because it cannot know whether another engine took the lock. It keeps the connection of the lock until its agents have ended.

When a look fails, the engine closes the connection that asks and opens a new one. The connection of the lock stays open. A server that refuses the new connection, because it is full for example, has answered, and the engine goes on while the connection of the lock is open. A server that is slow but answers within 10 seconds does not stop the engine.

#### How long the server keeps the lock of a dead machine

A server that hears nothing from a machine keeps its connections for about two hours by default. So a new engine would be refused for two hours after a cut of the network. beehest sets a shorter time on its lock connections only, the two of the engine and the one of the table step: the server ends them 90 to 100 seconds after the last sign of life from the machine (`tcp_keepalives_idle`, `tcp_keepalives_interval`, `tcp_keepalives_count` and `tcp_user_timeout`).

The engine gives up 75 seconds after the last look that the server answered, and then kills its agents. So the agents have ended when the server frees the lock. No engine ends the session of another engine.

With a connection pooler or a proxy between the engine and the server, the server hears from that machine and not from the engine. The time until the lock is free then depends on the pooler or the proxy.

An engine that finds open runs on Postgres at its start waits 8 seconds before it resumes them. In that time, an engine that lost the lock a moment ago learns it and ends its agents. A stop ends the wait, and the engine then resumes no run. The 8 seconds are the second between two looks, the 5 seconds that the kill of a process group takes at most, and 2 seconds for the link. In a measurement, the agents ended in time with a normal kill at a round trip of 1.2 seconds, and with the slowest kill at 0.2 seconds.

The workflow library protects the state in the gap: a step or a result of a run counts only for the process that owns the run.

Five cases stay open, and in each another engine can start while agents of the first one work. If the server restarts while the network cuts the first engine off, the lock is free at once, and the agents can go on until the 75 seconds end. The same holds when a pooler or a proxy ends its connection to the server while the engine cannot reach it. If the machine of the first engine sleeps for more than 90 seconds, the server frees the lock, and the agents can work for a few seconds after the wake. If the link from the first engine to the server is slower than in the measurement above, the engine learns of a lost lock too late. After a restart of the server, or when the server ends both lock connections, its agents ended 13.2 seconds after the loss at a round trip of 2.2 seconds. With the slowest kill at 0.9 seconds, they were stopped after 5.5 seconds and ended after 10.4 seconds. When the server ends only the connection of the lock, they ended 8.4 seconds after the loss at a round trip of 8 seconds. If a step runs in a systemd scope, the kill of its process group comes before `systemctl`. If `systemctl` hangs, only a process that left the group lives until the stop of the scope ends, up to about 16 seconds. The agents cannot write a result to the run in any of these cases.

An agent that ends its work while the database is away for longer than 75 seconds loses its result, and the next engine starts the step again.

#### The log and the stop while the database is away

Each worker of the workflow library writes a line for each failed try. On Postgres, the log handler of beehest writes the first connection error in full. While the same error repeats, it writes one line every 15 seconds, with the count in `repeated`. Two errors are the same when their texts differ only in numbers after a colon, such as the port of a connection. A different error always gets its own line. The line that says that the database is back gives the number of errors that no line counted.

A stop leaves the database alone when the engine lost its lock, when the last look got no answer, or when a round trip to the server takes more than one second. A stop makes 40 to 100 round trips, so it would take minutes on such a link. The engine then ends its agents and waits 3 more seconds for its workers. It says that the open runs stay open, and exits. The exit code is 1 if a worker was left. With a round trip just under one second, the stop still waits for the database and takes up to about 90 seconds.

#### The probe lock

A second file, `probe.lock`, serializes every check of `engine.lock` and every engine start. Each holder keeps it for a moment.

So a held `engine.lock` is always one of these:

- An engine.
- A `beehest cancel` that gives back a run when no engine runs. It holds both locks for the release, so a check waits for it.

The client commands that join a run, show the schedules, or cancel a run take these locks for the check only. The other client commands take none.

`beehest cancel` holds `probe.lock` from the cancel of the run to the end of its release. `beehest resume`, with or without `--on-this-build` or `--on-this-file`, holds it while it takes the claim and reads and reopens the tree of the run. DBOS commits each level of a cancel in its own transaction. Without the lock, a resume that reads the tree between two levels skips a child that is still open, and the cancel then cancels that child under the reopened run. With the lock, a resume reads the tree only before or after a cancel. A child that a resume finds open under a canceled parent belongs to a cancel that stopped, and the resume leaves it running. `beehest cancel` of the canceled run cancels it. The commands that hold, release or reorder a gate hold the lock while they read and change the gate, so no move to another build comes between the two. `beehest resume --on-this-build` of an open run holds the lock from its cancel to its rewind, as a move at join does, so no reader sees the run canceled in between.

#### The file `engine.version`

- The engine writes its version into `engine.version` with an atomic replace while it holds `probe.lock`. It removes the file when it stops.
- A client reads that file under `probe.lock`, so it never reads the version of a crashed engine.
- A client that finds `engine.lock` free removes a version that a crashed engine left.

#### The file `engine.info`

- The engine writes `engine.info` the same way, under the same `probe.lock` rule. It holds the mode (`run` or `serve`), the pid and the start time in UTC. It also holds `config`, the digest of the config that the engine loaded: a sha256 of the loaded config with the `BEEHEST_` environment overlay (every variable that sets a config value), without the config folder path and the project file paths. A comment-only edit and a move of the folder keep the digest.
- A client that starts a new run compares its own digest with `config`. If the two differ, the client refuses the start before it changes any run, and the message names the config folder and the `BEEHEST_` environment as the causes and tells the operator to restart `beehest serve`. A start with `--on-open replace` is refused before the cancel of the open run. An empty digest on either side means unknown and gives no refusal. An open run keeps its config and still joins.
- `beehest status` reads `engine.info` only while `engine.lock` is held. It prints `engine: serve, pid N, since T`, `engine: run, pid N` or `no engine runs`. While the digests differ, it adds one `config:` line that names both causes and says to restart `beehest serve`.
- The lock decides whether an engine runs. The file only describes the engine.
- A client that finds `engine.lock` free removes the version and the info that a crashed engine left.

#### A new state folder

Several processes can open a new state folder at the same time. The migration of the workflow library is safe for that.

#### The project of an item

An item belongs to the project that `run` names. `run` refuses an item that has an open run under another project.

### One item, end to end

The diagram shows one item through these steps. Each call to `bd`, `gh` or the agent CLI goes through `proc`.

```mermaid
sequenceDiagram
    autonumber
    participant F as flow (DBOS)
    participant C as claim
    participant B as bd (beads)
    participant A as agent
    participant K as gate
    participant G as gh (forge)
    participant O as owner

    F->>C: take the claim for the item
    C->>B: bd update --claim --actor holder
    B-->>C: claimed, or refused with the winner
    F->>F: pick the agent login of the run, at the first agent step
    F->>A: run the plan step
    A-->>F: plan
    F->>A: run the implement step with the plan
    A-->>F: output file
    loop until the full review approved, at most 6 candidates for the pull request
        loop up to 3 times, until a scoped review approves
            opt findings are due
                F->>A: run a scoped fix with the findings (goes on in the session of the last lane in fix rounds up to escalate_after, when both steps use one runner)
            end
            F->>A: run a scoped review of the diff, pinned to the head of the worktree
            A-->>F: verdict
        end
        F->>K: run the gate of the candidate on the base, then the checks before review and the mutation run
        K-->>F: passed, head and report
        opt every check passed
            F->>A: run the full review, pinned to the head that passed
            A-->>F: verdict
        end
    end
    opt the loop used all of its candidates
        F->>O: pause with the question
        O-->>F: answer
        F->>A: run the settle step with the answer
    end
    opt the loop ended approved
        F->>G: mark the pull request ready at the pinned head, then wait for the owner
    end
    F->>F: remove the worktree if it is clean and on a remote tip
    F->>C: release the claim
    C->>B: bd unclaim --if-assignee holder
```
