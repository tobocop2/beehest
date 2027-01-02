# Workflow files

Part of the [beehest architecture](../architecture.md).

A workflow is one Starlark file. The engine calls its `main` function with the work item, and each builtin call except `struct`, `json`, `paths_outside`, `closing_references`, `keep_issues` and `forbidden_patterns` runs as a recorded DBOS step, so a restart replays the file and never runs a finished step again. This part lists the builtins, their arguments and results, the pinning of files, the static check and the examples.

## Workflow files

### The file

- One Starlark file (`workflow.star`) is one workflow.
- The file defines `def main(item):`. The engine calls it with the work item.
- Control flow is plain Starlark: `if`, `for` and `def`. The dialect has no `while`, no recursion and no top-level control flow, so a run always ends.
- A run stops after one million instructions.
- A method value, such as a prompt or a model name, is a value in the file and never a Go constant.

### `finish`

The file can also define `def finish(item):`.

- The engine calls `finish` after `main` on every end of the run except a cancel: success, error and a command stop.
- `finish` runs for an item that a user started, not for an item that `spawn` started.
- If `main` fails and `finish` fails too, the run reports both errors, with the error of `main` first.
- `beehest check workflow` refuses a `finish` that does not take one parameter.

### Builtins

The engine predeclares `agent`, `base_fetch`, `base_tip`, `cancel`, `ci_sweep`, `command`, `earlier_calls`, `earlier_reads`, `env`, `facts`, `first_of`, `gate`, `gather`, `hand_off`, `host_teardown`, `host_up`, `integration_pull`, `issue_assignees`, `issue_edit`, `issue_state`, `item_comment`, `item_create`, `item_list`, `item_read`, `item_status`, `item_stop`, `landing_proof`, `lease_release`, `lease_take`, `merge`, `next_pass`, `now`, `patched`, `pr_checks`, `pr_closing`, `pr_comment`, `pr_edit`, `pr_feedback`, `pr_fetch`, `pr_history`, `pr_list`, `pr_merged`, `pr_open`, `pr_read`, `pr_review`, `pr_state`, `pr_take`, `pr_thread_resolve`, `preflight`, `progress`, `publish`, `push`, `push_tag`, `recv`, `remote_branch`, `round_cut`, `round_land`, `round_pass`, `round_sync`, `run_read`, `sandbox`, `send`, `sleep`, `spawn`, `stream`, `wait`, `write`, `struct` and `json`. These names are the builtins of the step modules that the composition root passes, plus `struct` and `json`. The check, the keyword unpack of the run and the client read that one list. A second step module adds its names to the list and needs no change in the engine.
`json` is the `json` module of the Starlark library (`json.decode`, `json.encode`, `json.indent`). It is pure, so it records no step.

#### Recorded steps and replay

- Each builtin except `struct` and `json` takes keyword arguments, runs as a recorded DBOS step, and returns a struct of its outputs.
- The step is recorded under the name `<builtin>:<name>#<n>`. `name` is the argument of the call. `n` counts the calls of that builtin, whatever their names, so a call in a loop gets a new record in each round.
- Every `wait` call also records a step under this name, after the work of the call.
- A restart replays `main` from the top. Each call finds its record and returns the recorded outputs, so a finished step never runs again. The same code makes the same calls in the same order.
- A step that was running when the engine stopped has no record, so it runs again on resume. The next subsection says what that means for each builtin.

#### A step that ran when the engine stopped

DBOS records a step only when the step ends. If the engine stops after the effect of a step and before its record, the resume runs the step again. A step is safe to run twice when the tracker, the forge, the host or the inbox answers the repeat. Five bases make a step safe, and each row names the one it uses.

1. Check first. The step reads the state and sends no second write.
2. A cited rule. The call is documented to treat a repeat as no change, and a test pins the exact call.
3. The same value. A repeat sets the value that is set already, and no page states that this is a no-op. The status and comment writes of the `local` tracker use this basis.
4. The library. DBOS replays the step and not beehest: `spawn` and `sleep`.
5. The inbox of the run. A message counts as taken only when a record of the run holds it, and a second message with the same key stores nothing: `wait`, `recv`, `first_of` and `send`.

The module table (`stepmodules.go`) lists the kinds that park on a crash. A park asks the owner before the program runs again. A `write` with no `read_back` is the only park.

Three cases are not safe today, and a later change fixes each of them.

| Builtin | A repeat after a crash | Why |
| --- | --- | --- |
| `item_create` | Safe. It files no second item, and `created` is false. | The tracker finds the item by the key, which is the run id plus the `key` of the call. With `shared = True` the key is the `key` of the call alone. |
| `item_comment` | Safe. | GitHub and beads read the comments first and find the key. The `local` tracker inserts the comment under its key and ignores a second insert of that key. |
| `item_status` | Safe. | GitHub and beads read the state and the labels first and run only the commands that change them. The `local` tracker sets the state, and the same state again changes nothing. |
| `pr_comment` | Safe. | The forge reads the comments of the pull request first and finds the key. |
| `pr_review` | Safe. | The forge reads the reviews of the pull request first and finds the key. |
| `pr_checks` | Safe. It is a read. | The call writes nothing. |
| `pr_edit` | Safe. It reads each text first and writes only a text that differs. After a crash between the write and the record, `changed` is false. | The forge compares the text on the pull request with the text of the call. |
| `issue_edit` | Safe. It reads the labels and the milestone first and writes only the difference. After a crash between a write and the record, `changed` is false. | The forge compares the labels and the milestone of the target with the call. |
| `pr_open` | Safe. It opens no second pull request, and `created` is false. | The forge looks for an open pull request on the branch first. |
| `push` | Safe. | Git exits 0 when the branch is already at the head, and checks no lease then. A replay of a push that landed passes. |
| `push_tag` | Safe. | Git exits 0 when the tag is already at the head, and never moves a tag. A replay of a push that landed passes. |
| `ci_sweep` | Safe. | The step reads the runs again at each call. A run that was cancelled is no longer active, and a run that was started again is no longer cancelled, so a second call writes nothing. |
| `round_sync` | Safe. | The step reads the trunk, the round branch and the open sync pull request first. A merge that is done shows no new commit, and an open sync pull request is found, not opened again. |
| `round_land` | Safe. | The merge is pinned to the head that the gate ran on. A pull request that is merged at that head reads as a landing that is done. A pull request that is merged at another head is refused. |
| `round_cut` | Safe. | The step reads the new branch first and makes it only when it is missing. A pull request that already targets the new branch is not moved again. |
| `integration_pull` | Safe. | The step finds the open integration pull request first, and writes a body that it builds again from the merged pull requests and the text of the body that it does not write, so a repeat writes the same body. With the `title` keyword it then writes the title with the count of merged pull requests, and a repeat writes it only when it differs. |
| `lease_take` | Safe. | The holder is a child run with a fixed id, so a replay finds the row that the first run queued. The wait and its deadline are recorded steps. Test: `TestLease_KeptOnResumeOfOpenRun`. |
| `lease_release` | Safe. | The mark `lease_release:<name>#<n>/free` is a recorded step that the holder reads from the steps of the run. Test: `TestLease_ReleaseIsARecordedStep`. |
| `pr_take` | Safe. | The notice step reads the comments first and posts no second notice. The take step claims a pull request that it already holds without a change. |
| `merge`: each member | Safe. | The step `merge:<name>.intent#<item>` is recorded before the merge of the member. The forge shows the pull request as merged at the gated head, so the step counts it as done. A draft that the step marked ready is not marked again: the intent says that it was a draft. The wait for its checks is a recorded sleep and a recorded read for each round, so a resume goes on at the round that it reached. |
| `spawn` | Safe. It rests on the library. | The child run has a fixed workflow id, and DBOS returns the recorded child for it. A test stops the parent while it waits in `gather`, after `spawn` returned, and shows one child run with the same id after the resume. No test reaches the window inside the start call, between the child row and the record of it in the parent. |
| `publish` | Safe. | The event writes and the list of keys are one recorded step, and a repeat sets the same value again. |
| `send` | Safe. | The send stores the message inside its recorded step. If the engine stops before the record, the resume sends again with the same message key, and the inbox stores nothing for a key that it has. |
| `recv` | Safe. | The deadline and the take of the message are recorded steps. A stop during the wait records no take, so the message stays on the inbox and the resumed run takes it. |
| `stream` | Safe. | The deadline and the read are recorded steps. A resume returns the recorded entries and the cursor, and a crash inside the read runs it again from the same cursor. |
| `wait` | Safe. | The deadline and the take of the answer are recorded steps. A resume waits only the time left, and a stop during the wait loses no answer. |
| `sleep` | Safe. | The wake time is a record of the run. A test stops the engine in the middle of a sleep, and the resumed run sleeps only the time left. |
| `write` with `read_back` | Safe. | The read-back runs first and finds a write that is done. |
| `write` with no `read_back` | Parks. The run records the step `<name>/begin` before the program. A resume that finds the begin record and no record of the step asks the owner for `rerun`, `done` or `stop`. | Neither beehest nor the forge can tell if the outside system dropped the repeat. `rerun` runs the program with the same key. `done` returns `skipped` true and rc 0, and runs nothing. `stop` fails the run. A write that failed and then resumed does not park: the rewind cuts the begin record. |
| `write` undo | The undo is a recorded step named `undo:<write step>`. A crash during the undos runs the one that has no record again with the same key. | The undo must be safe when nothing happened (see `undo`). A repeat after the effect depends on the program. |
| `command` with no `host`, and `gate` with a program on this machine | Runs again. | By design. Put an outside effect in `write`. |
| `sandbox` | Safe. | The call builds a setting value and changes nothing outside the run. |
| `command` or program `gate` with a `host` that is this machine | Runs again, after the next start killed the program of the first run. | The process group and the scope of the program are in `agents.pgid` while it runs. Put an outside effect in `write`. |
| `gate` with a host job, `command` with `host` or `slots`, and the gate of `merge` | Safe. | The host job is its own recorded step (`gate:job`, and `command:job` for a command with a host and a slot class). A crash during the wait finds the job id on record and waits for the same job. A crash between the submit and its record sends the job again with the same key, and the host starts no second job for a key it holds. A command with a host and retries, or in a build with no slot classes, stays one step. |
| `host_up` | Not safe today. If the crash came after the launch, the repeat finds the host up and reports `started` false, so `host_teardown` does not stop it. | The step cannot tell its own launch from a host that was up already. A later change adds a start mark. |
| `host_teardown` on SkyPilot | Not safe today. If the crash came after the delete, the repeat cannot read the work root of the deleted cluster and reports `down` false with a reason. | The step reads the host before it checks that the host exists. A later change makes a missing host count as down. |
| `host_teardown` on ssh and Slurm | Safe. | The step banks the work and leaves the machine up. The bank reads first and pushes only what is not banked, so a repeat pushes nothing. A test runs the bank once, and none runs it twice. |
| `agent` | The step is a lost step. It resumes the session or runs again with a note. | `durable-loop.md` describes the start mark of a phase. |

The reads (`item_read`, `facts`, `now`, `env`, `item_list`, `pr_list`, `pr_merged`, `run_read`, `preflight`, `earlier_calls`, `earlier_reads`, `pr_closing`, `base_tip`, `landing_proof`, `issue_state`, `gather`, `progress`, `stream`) change nothing outside the run, so a repeat is safe. `base_fetch` moves only `origin/<base>` in the worktree of the item, so a repeat is safe too.

#### The folder of a program

- A `command` call, and a `gate` call that names a program, run in the worktree of the item. With `at`, they run in a checkout of a fetched pull request (see `pr_fetch`). A `command` with `host` gets files of the repository only with `at` (see `host` and `at` of `command`).
- A round item (`round/<base>`, or `stream/<name>/<base>` for a stream of a round with streams) always has a worktree. The engine makes it after the claim and before `main` runs. The worktree is detached at the tip of `origin/<base>`, and every step of the item uses this one folder. If the remote has no branch `<base>`, the item stops and the error names the base. The worktree is made in a recorded step, which stores the commit that the worktree starts at. A resumed run does not make it again and keeps that commit, even when the base moved. A fresh run that finds the worktree that an earlier run kept moves it to the tip of `origin/<base>` when it is clean. If the kept worktree has tracked or untracked changes, or commits that no remote branch holds, the fresh run moves the whole worktree with `git worktree move` to `<state>/kept/<project>/<item>/<n>`, where `n` is the first number with no folder. Git still lists the moved worktree, with its changes, its untracked and ignored files and its commits. The fresh run then adds a clean worktree, detached at the tip of `origin/<base>`, in the folder of the item. `beehest status` names the kept folder on the line of the run (`kept worktree: <folder>`, the field `kept` in the JSON output), also when the clean worktree cannot be added after the move. Nothing removes a kept folder. If git cannot move the worktree (a locked worktree, for example), the fresh run stops, and the error names the worktree and what it holds, and says to move the folder away. The next fresh run then adds a clean worktree. The moved folder keeps its files, but not its commits. Git in the moved folder changes the new worktree of the item, so the error says to run none there. A resume keeps the worktree in place with its changes. The commit that the engine placed the worktree at, and its history, are not work of the item: a force-push of the base alone does not make the fresh run move the worktree. Nothing else moves the worktree. If someone removed the worktree, the next step of the item that uses the folder makes it again, detached at the stored commit, never at the newer tip of the base. The commits of earlier steps went with the removed worktree. If the clone no longer holds the stored commit, the step stops with an error that says to start the item again. Two steps that find it removed at the same time make it once. A worktree made again holds no start mark of a lost agent step, so the note to the agent says that the worktree is not the one that the step started in, and claims no change: the work of the step went with the removed worktree. A run of a round item that an older build started does not move to this build with `resume --on-this-build`. A step that needs the newest tip of the base runs `git fetch` itself. A round item of a project with no repository gets no worktree: its programs run in a new empty folder, as below.
- Any other item with a worktree that an earlier run kept keeps its branch, its index, its files and its commits. The first step of each run fetches the base branch of the item, and moves only `origin/<base>` in that worktree, so a check that compares with that base reads it as the remote held it at the start of the run. The base of the item is the base that the run names, and else the base branch of the project. This step fetches no other branch: `review_fix` fetches the `base` that it is given with `base_fetch`, and a workflow that calls `before_review` with another base calls `base_fetch` first. The gate fetches its own base. The step is recorded: a resumed run keeps the `origin/<base>` that the run read. To compare with a newer base, cancel the run and start a new one. If the fetch fails, the run stops. A fetch that reaches its time limit says so, and the engine does not ask the remote for its branches. For any other failure, the error says to repair the access to the remote, or, when the remote has no branch of the base, names the branch. It names `beehest resume <item>`, which fetches again. A branch of the item that does not hold the new tip of the base is not a descendant of the base, and `before_review` refuses it, also when an earlier run passed it. Merge `origin/<base>` into the branch in the worktree, then run the item again. If the last run failed, run `beehest cancel <item>` first, because a resume replays the recorded checks.
- An item with no worktree, such as the parent of the swarm example, gets a new empty folder in the temporary folder of the system. Beehest removes it when the program ends, so the program never reads or writes the folder where `beehest` started. Such a program reads a repository by its address (`git ls-remote <url>`) or through `gh`.
- A `gate` call with no program, and an `agent` call, need a worktree and refuse an item that has none.

### Item fields

`item.<field>` reads a field of the work item, such as `item.id`, `item.title`, `item.body` or `item.severity`. The severity is `P0` to `P3`, or `P?` when the tracker keeps none.

### `env`

`env("<NAME>")` reads a variable of the engine environment. The value is recorded, so a replay sees the value of the first run.

- A name that is not set fails the step and names the variable, unless the call gives `default`, which is then the value.
- `env` refuses a name that starts with `DBOS__` or `BEEHEST_`, a name that ends in `_KEY`, `_PAT`, `_DSN` or `_AUTH`, the names `PAT`, `AUTH` and `DSN`, a name that holds `_PAT_` (such as `GH_PAT_OLD`), and a name that holds `TOKEN`, `SECRET`, `PASSWORD` or `CREDENTIAL`. `env` also refuses a variable whose value holds `scheme://user:password@` with a password that is not empty, whatever the name. `env` also refuses to read `SSH_AUTH_SOCK`. The check refuses a literal name, and the call refuses any name, such as one that the workflow builds. So no value of a workflow holds the path of the agent socket of the engine. `OAUTH` is not a secret name.

### `now`

`now()` takes no argument and returns the time as RFC 3339 text in UTC, with whole seconds and no fraction, such as `2030-01-02T03:04:05Z`.

- In a dry run, the clock of each run starts at `2030-01-02T03:04:05Z`. A `sleep` moves it by its duration, and a wait that ends on its `timeout` moves it by that time. Nothing else moves it, so the time that the machine needs does not change what `now()` returns or the times that the dry run prints. The commits of the dry-run repository have the start time too.
- Paths of temporary folders and generated ids still differ between two dry runs. A `first_of`, a `gather` or a `stream` waits for its child in real time. The number of `look` steps of a `first_of` depends on when the child ends, and a call whose child works for about as long as the `timeout` can end either way.
- It runs as a recorded step named `now#<n>`, so a replay after a crash returns the first reading and never reads the clock again.
- A workflow has no other clock. A script that needs the time uses `now()`, and passes the text to a command if it must compute with it.
- `beehest check workflow` refuses a keyword argument to `now`, and the run refuses any argument.

### `sleep`

`sleep(duration, name="")` pauses the run for the duration and returns a struct with one field, `slept`: the seconds that this execution slept.

- `duration` is required text, such as `"90s"` or `"10m"`. It must be above zero. `beehest check workflow` and the run both refuse zero, a negative value, text that is no duration, and a missing duration.
- The sleep is the durable sleep of the engine. The engine records the wake time and waits for it in parts, each at most one poll long, so a sleep of the machine does not make the wait late by more than a part. A clock that is set forward ends the sleep early, because the engine cannot tell it from a sleep of the machine. A run that stops during the sleep and continues later sleeps only the time left, and a wake time in the past ends the sleep at once.
- The call records the steps `sleep:<name>#<n>/start` (a marker with no value) and `sleep:<name>#<n>`, with the record of the wake time, `DBOS.sleep`, between them. The marker tells the call from the other sleeps of the engine. `beehest status` shows `sleeps until <time>` for a run that is in the sleep.
- A cancel of the run ends the sleep, as it ends a wait.
- A dry run sleeps no time. The call records its marker step `sleep:<name>#<n>/start` and returns `slept` 0, and the record `DBOS.sleep` does not appear. A dry run ends `wait` and `recv` at once in the same way (see `beehest check workflow`).
- `sleep` records `slept` once, so a replay returns the first value. After a stop in the middle of the sleep, `slept` is the time that the second execution slept.

### `lease_take` and `lease_release`

`lease_take(lease, timeout="30m", name="")` takes a named lease and returns a struct with one field, `acquired`. `lease_release(lease, name="")` frees a lease that the run holds and returns a struct with one field, `released`.

- A lease holds one run at a time. The name is scoped to the project of the run: two projects can use one name with no wait.
- `lease` is required text. It holds letters, digits, dots, dashes and underscores. `timeout` is a duration above zero. The default is 30 minutes.
- A call that finds the lease held waits in the order of arrival. After `timeout` it returns `acquired` false. The call does not fail the run. The script decides what follows.
- The run holds the lease across all the steps until `lease_release`, or until the run ends. A run that ends, fails or is canceled frees its lease at most two polls late.
- `lease_take` of a lease that the run holds is refused, and so is `lease_release` of a lease that the run does not hold, including one with `acquired` false.
- A child run does not inherit the lease of its parent. A run that holds a lease and gathers a child that takes the same lease ends the wait when the timeout of the child ends.
- The lease is a holder run on the queue `lease`, with the partition key `<project>/<lease>` and a limit of one. The holder starts when no other holder of the same key runs. Its start is the hold.
- The call queues the holder run, then records `lease_take:<name>#<n>/deadline`, `lease_take:<name>#<n>/wait` and `lease_take:<name>#<n>`. `lease_release` records `lease_release:<name>#<n>/free` and `lease_release:<name>#<n>`. A call with no `name` records the same steps with no `:<name>`, such as `lease_take#<n>/wait`.
- A resume of a failed run reopens the holder, which ended in error, and takes the lease again before it replays the steps inside. A resume of a canceled run does the same when the cancel ended the holder. A holder that waits in the queue again, because an earlier resume stopped halfway, counts as ended. A holder that was released, or that a take canceled at its timeout, is never reopened.
- A dry run takes the lease at once and queues no holder. The refusals above hold in a dry run.

### `facts`

`facts()` takes no argument and returns the facts of the project of the run as a struct.

| Field | Kind |
| --- | --- |
| `repo`, `source`, `forge`, `tracker`, `base_branch`, `gate`, `gate_steps`, `build_host` | The project value of that name. |
| `vars` | Dict. The `vars` of the project file, as written, and frozen. Every setting of a workflow is a key of it. |
| `runners` | Dict. One entry for each runner of the config, by its name, with the field `loads_skills`: true when the agent CLI has a line that loads a skill before the first turn, false for Codex, Gemini and OpenCode. The project file does not set it. A workflow reads it to refuse a step before any agent starts, for example a step with the `skill` keyword. |

- A fact that the project file leaves out is empty text, an empty list or an empty dict, never a missing field. A key that `vars` leaves out is missing: read it with `facts().vars.get("key", default)`.
- The call is a recorded step named `facts#<n>`, so a replay returns the facts the run started with and never reads the config again.
- A workflow passes the struct in the `inputs` of an agent call, and the prompt reads a field as `{{ .facts.<field> }}` and a setting of `vars` as `{{ index .facts.vars "<key>" }}`. The `index` form gives nothing, and no error, for a key that `vars` leaves out. The agent reads no file for it.
- A prompt declares a skill with the template function `skill`, as `{{ skill "name" }}` or `{{ skill .facts.vars.review_skill }}`. The function renders the plain name. The step gets the skills that its prompt declares, with a sandbox or without one. A Claude step sees only those skills. A step of another CLI can also see other skills of the runner (see [the skills of a step](sandbox.md#the-skills-of-a-step)). If the runner lacks a declared skill, the step stops before the agent starts. `beehest check workflow --project <name> --dry-run` checks each runner of the config for each skill that the prompts declare, and exits 1 with one line for each runner and skill that is missing. The dry run renders the prompt, so it refuses a name that is no folder name. `beehest check workflow` without `--dry-run` reads no prompt.
- In a dry run the facts are empty, except `vars`. `beehest check workflow --project <name> --dry-run` gives `vars` the value of that project. Without `--project`, `vars` is an empty dict.
- `beehest check workflow` refuses a field that `facts()` does not return.

### Loading files and pinning

A file loads another file with `load("//file.star", "name")` for a file in its own folder, or `load("@beehest//queue.star", "queue")` for a library in the binary. The file `examples/remediation/review_fix.star` holds the review and fix loop of the remediation method as the function `review_fix`. A project that wants the loop copies the file into its folder and loads it with `load("//review_fix.star", "review_fix")`. The function names no model: the argument `steps` gives the model and the runner of each step, and the arguments `design_after`, `void_reruns`, `void_asks` and `escalate_after` give its limits. The remediation example reads them from `vars.round` (see "The steps and the limits" in `durable-loop.md`).

The function `review_fix` gives each finding of a review a stable id across the fix rounds. A review writes the output `findings` as a JSON list, a fix writes the outputs `resolved` and `wontfix`, and the result carries the field `ledger`. A caller that passes an argument `ledger` gets the refusal for an unknown argument. `beehest check workflow` needs no change, because `review_fix` is a Starlark function and the check reads only literal `agent` calls. See "The ledger of the review loop" in `durable-loop.md`.

At the start of a run, the engine pins the SHA-256 of the workflow file and of every file it loads.

- A run continues with its pinned path. `beehest resume` takes no file, and `beehest run` ignores `--workflow` for an open run.
- Each file must still have its pinned hash. A changed file refuses the run. To go on, restore the file, run `beehest resume <item> --on-this-file` (next section), or cancel the run and start a new one.
- A different workflow file never applies to a run that is open.

#### Change a workflow file under an open run

`beehest resume <item> --on-this-file` puts an open, failed or cancelled run on the workflow file as it is on disk now. The author runs it once, after the edit. An edit never moves a run by itself.

- The command reads the workflow file and each file it loads, and stores that pin on the run. The run keeps its id and its finished steps, and replays them over the new file. But an agent call whose line or column moved runs again and costs again, also when only a comment above it moved it. The same is true for each agent call in a loaded file that has a new name, also when no line moved. A child run of the run takes the same pin.
- A change after the step that the run reached goes on at once, and the run ends done on the new file.
- An edit of an `agent()` call that failed or was cancelled reaches the agent when the call runs again. This holds for `max_budget_usd`, `max_context_percent`, `model`, `runner`, `timeout`, `idle_timeout`, `subagents`, `resume` and `outputs`.
- An edit of `fallback` reaches a call that failed or was cancelled at its next start. A call that finished keeps its result. If the edit removes the fallback, the call goes on with its own runner, which costs its normal price. [Configuration](configuration.md) gives the rules.
- An edit of `prompt`, `inputs` or `data` of such a call does not reach the agent, because the run recorded the prompt and the data before the agent started. The same holds for `sandbox`, `skill`, `pin` and `label`. An edit of `edits` ends the run as failed, as a change before the reached step does. To use such an edit, run `beehest cancel <item>` and start a new run.
- A change before the reached step ends the run as failed at the first step that differs. The error names the line of the file, the recorded step and the commands that go on. No new step runs, and nothing that the run wrote is undone. To finish the run, restore the file and run the command again. To start the item again with the changed file, run `beehest resume <item>`, then `beehest cancel <item>`, then `beehest run <item>`.
- A file that did not change since the run started is no error. A run that ended resumes as `beehest resume` does, and an open run is reopened.
- A second `--on-this-file` on the same edited file does what the first one does. Steps and children that finished keep their results.
- A run of another build is refused, as `beehest resume` refuses it. Give `--on-this-build` and `--on-this-file` together to move the run and put it on the file in one move.
- A run that is open is cancelled and reopened under `probe.lock`, as `--on-this-build` does it. The claim lease of the run must have ended.
- A run that a changed file refused names the command in its error.
- A child that failed runs again on the new file, at each level of children, also after a plain `beehest resume` that refused the file. A child that finished keeps its result.
- A child runs again only if the edited file still starts it. A failed or cancelled child that the file no longer starts stays as it ended and costs nothing.
- `--on-this-file` also runs a child again that `beehest cancel` ended, if the edited file still starts that child. A plain `beehest resume` leaves it cancelled.
- After the command, a failed child stays failed in `beehest status` until the run reaches the place where it starts the child.
- A run that ended is refused while a run below it still runs, at each level of children: the result of that run can come from the old file. Wait until it ends, or run `beehest cancel` for its item on the build that started it, then run the command again.

#### Change a step before the reached step: `patched`

`patched("<name>")` lets an author change a step before the step that an open run reached, so the run replays after `--on-this-file` and does not fail. The call returns true for a run that has not passed the call, and false for a run that has. Put the new steps in the true branch and keep the old steps in the false branch.

- A new run, and an open run that did not reach the call, take the true branch. The run records the marker `DBOS.patch-<name>` before the new steps. The dry run of `beehest check workflow` shows it as a row.
- A run that passed the call takes the false branch and replays its recorded steps with no failure.
- A name is letters, digits, dots, dashes and underscores. One run calls each name once, and a second call with the same name is refused by name.
- Keep the old branch while any run that passed the call can replay. See `durable-loop.md`, "Change a builtin that old runs replay", for when the branch goes. A call that stays costs one recorded step, so remove it only when no open, failed or cancelled run recorded its marker. No builtin wraps `DeprecatePatch`: a call that stays is harmless, and the removal is rare.

#### Pinned scripts

A `command` call pins its script like a loaded file when all of these hold: the `run` list is a literal list, the call has no `host`, and the first word is a path to a file.

- The repository is the nearest folder with a `.git` entry at or above the workflow folder.
- A relative path resolves against the root of that repository, not against the work tree or the folder where the command runs.
- A word with no `/`, such as `git`, names a program on the path and is not pinned.
- A script outside the repository is pinned when the first word is a path to a file that starts with `#!`. The path is absolute, or relative and leaves the repository. A link is pinned by the content of its target.
- The run records the SHA-256 of such a script, and a changed or deleted script refuses the run with its path.
- A compiled program outside the repository, such as `/bin/sh`, is not a script of the workflow and is not pinned. A file that the user cannot read is not pinned either.
- A run that an older build started recorded no outside script, and it resumes even when such a script changed.
- A script on a build host is not pinned.
- A `command` call whose `run` list is not a literal list of texts is not pinned either, and the refusal counts such calls.
- A changed script refuses the run in the same way as a changed workflow file.

#### Resume and pinned files

A run that `beehest resume` reopens restarts under its pinned bytes only. `resume` reads no workflow file, and it reopens the run even when the file changed. The replay then compares the hash of each pinned file, and ends the run as failed with the name of the file that changed. Restore the file and run `beehest resume` again.

### Tracker builtins

The `item_` builtins change or read the tracker of the project.

| Call | Returns |
| --- | --- |
| `item_create(title, key, body, parent, assignee, severity, operator, failure, forbid_text, shared, name)` | `id`, `created`, `error` |
| `item_status(id, status, name)` | `id`, `status` |
| `item_comment(id, text, key, forbid_text, name)` | `id` |
| `item_read(of, name)` | `found`, `id`, `fields`, `comments`, `parent`, `foreign` |
| `item_stop(step, code, reason, id, name)` | `recorded` |

`item_stop` records the stop of an item in the result of the run, as the stop of a command does: the step, the exit code and the reason. It writes nothing to the tracker. `code` is 1 or more, and `step` and `reason` are not empty. The stop counts only for the item of the run. When `id` names another item, the call records nothing and returns `recorded` false. The library function `claim_stop` calls it.

The `key` is required, and the engine joins it to the run id. `item_create` with `shared = True` is the one exception.

#### `item_create`

- When a resume follows a lost step record, `item_create` returns `created` false and the id of the first item.
- `assignee` is optional. The default is no assignee. The `local` tracker keeps no assignee and refuses the keyword. GitHub files the issue with that assignee. beads files the item with that assignee.
- `severity` is optional, one of `P0` to `P3`. The call refuses any other text before it writes.
- `operator` is an optional bool.
- `failure` is `"raise"` (the default) or `"return"`. With `"return"`, a write that the tracker refuses and a text that `forbid_text` refuses give the cause in the field `error`, with an empty `id`, and the run goes on. The cause names the position of a pattern and never the text. A bad argument ends the run in both modes.
- `shared` is an optional bool. The default is false: the engine joins the `key` to the run id, so two runs never share an item. With `shared = True` the engine uses the `key` as it is, and it holds a file lock of the key in the state folder around the lookup and the create, so two runs of the project on this host that give the same key at the same time get one item. The lock does not reach another host: two hosts that share one tracker can still file two items for one key. Put in the key what makes the item unique in the project, such as the repository and a pull request number.

| Tracker | `severity` | `operator` |
| --- | --- | --- |
| GitHub | Filed as the label of that name. The adapter creates the label when the repository has none. | Files the label `operator`. The adapter creates the label when the repository has none. |
| beads | Filed as the priority. | Files the label `operator`. |
| `local` | Refused, because it keeps no severity. | Refused, because it keeps no labels. |

#### `item_status`

A status is `open`, `closed` or `hold`. On GitHub, `hold` is the label `hold`. The adapter creates the label in the repository when it does not exist.

#### `item_read`

`item_read(of, name)` reads an item.

- `of` is `"self"` (the default, the item of the run) or `"parent"`.
- `fields` is a dict of the fields that the tracker declares for the item: `id`, `title`, `body` and `severity`.
- `comments` is the list of the comments, oldest first, with no `beehest-key:` line. Each comment is a dict with `text`, `foreign` and `engine`. `foreign` is true when another account than the owner wrote the comment. In every read, an account that the project lists in `trusted_authors` counts as the owner (see [trust](trust.md#the-accounts-that-a-project-trusts)). `engine` is true when beehest wrote the comment: the account is the owner, and the last line of the text in the tracker is a `beehest-key:` line. Any account can type such a line, so a foreign comment never has `engine` true. Each comment of the `local` tracker has it, because only beehest adds one there. When the owner adds words below that line, `engine` is false and `text` holds only the added words. A row that an older build recorded has no `engine`.
- `foreign` is true when another account than the owner wrote the item read. It is false when nothing was read.
- The `title` and the `body` of a foreign item are empty, and so is the `text` of a foreign comment, unless the run may hold foreign text (see [trust](trust.md)). The list keeps its length and its order, so a workflow counts the comments that it cannot read. A comment of the owner on a foreign item passes, because each comment is judged on its own author. The `id`, the `severity` and the `parent` pass.
- `parent` is the id of the parent of the item read, or an empty text.
- With `of = "parent"` and an item that has no parent, `found` is false and the other values are empty.
- A round item has no tracker issue, so `found` is false and the other values are empty, with no tracker read.
- The read is a recorded step, so a replay returns what the first start read and does not read the tracker again.
- The comments and the parent come from the tracker through the optional reader contract. The `local` tracker and beads serve both, and they write only owner text, so no row of theirs is foreign. GitHub serves both through the REST endpoints for comments and for the parent issue; an issue with no parent gives an empty `parent`.
- A tracker with no parent link (Trello) serves comments only. With `of = "parent"` the call fails with an error that names the project and the tracker, and `beehest check workflow` reports each literal `of = "parent"` call first. A read of the item itself gives an empty `parent`.
- A tracker with no reader fails the call with an error that names the tracker.
- In a dry run an item has no comments and no parent.

### Pull request builtins

`pr_comment`, `pr_review`, `pr_edit` and `pr_open` refuse a project with no repository. `pr_comment` and `pr_review` fail for an item with no pull request, unless the call gives `pr`. In a dry run they act on the dry-run pull request and write nothing.

#### `pr_comment`

`pr_comment(text, key, pr, failure, forbid_text)` adds a comment to the pull request `pr` of the project, or to the pull request of the item when `pr` is left out or is 0, and returns `number` and `error`. The forge reads the comments first, and posts only when none holds the line `beehest-key: <run id>:<key>`. A replay after a crash therefore posts once.

A `pr` below 0 is refused before any post. A round item has no pull request of its own, so a round passes the number that `round_integration` returned to comment on the integration pull request.

`failure` is `"raise"` (the default) or `"return"`, as for `command`. With `"return"`, a post that fails gives the text of the failure as `error`, with `number` 0, and the run goes on. A post that works gives an empty `error`. Any other value is refused before the post.

#### `pr_review`

`pr_review(head, event, text, key, pr, failure, forbid_text)` posts a review on the pull request `pr` of the project, or on the pull request of the item when `pr` is left out or is 0, and returns `number` and `error`. `head` is the full 40-character commit id that the workflow read, and the review is attached to that commit. `event` is `"approve"`, `"request_changes"` or `"comment"`. A short, empty or non-hex `head` and any other `event` are refused before any call.

The step reads the pull request first. It posts nothing and fails with the cause `ErrHeadMoved` when the head of the pull request is not `head`, and it fails the same way when the pull request is not open. With `failure = "return"` the text of the failure is the field `error`, `number` is 0, and the workflow can read the new head and review again. The forge reads the reviews first, and posts only when none holds the line `beehest-key: <run id>:<key>`.

A forge without the ability `posting reviews` fails the step with `ErrNoCapability` before any read. The review is posted as the `writer` credential. The `reviewer` credential does not exist yet, so the workflow posts `"comment"` or `"request_changes"` and no approval. A dry run shows the step with `number` 1 and writes nothing, and it reads no head.

#### `pr_edit`

`pr_edit(title, body, expect_title, expect_body, failure, forbid_text, name)` replaces the title, the body or both of the open pull request of the item. It returns `number`, `changed`, `title`, `body`, `old_title`, `old_body` and `error`. There is no `pr` keyword: the step edits the pull request on the branch of the item and no other.

- The call gives `title`, `body` or both. An empty text leaves that part alone, so a workflow cannot clear a body. `expect_body` needs `body`, and `expect_title` needs `title`. `beehest check workflow` reports each of these before the run.
- The step reads each part that the call gives. A part whose text on the forge equals the new text is not written. A part with `expect_title` or `expect_body` set, whose text on the forge is neither the expected text nor the new text, is refused, and the step writes neither part.
- A line ending of CRLF reads as LF in the compare. An `expect_body` may have one more line break at its end, because v0.1.0-alpha.11 recorded the body of a GitHub pull request so. The text is written as given.
- The step writes the body, then the title. If the title write fails after the body write went through, the result still shows the body with its old text. With `failure = "return"` the result holds `changed` true, the old body and the error. Otherwise the step fails and the error holds the old text, because a failed step records no result. The repeat skips the body and writes the title.
- With `failure = "return"`, a call that wrote nothing because a text moved or a write failed returns `number`, and the texts that stand on the pull request as `title` and `body`, next to `error`. A pull request that another account wrote, or whose author the forge did not name, gives `number` 0 and no text. The step is done, so the log of the engine names the step and the cause.
- `title` and `body` are the text on the pull request after the call, and are empty for a part that the call did not give. `changed` is true when this call wrote a part. `old_title` and `old_body` are the text that the call replaced. They are set only for a part that the call wrote, and only after the author check of the write passed.
- After a crash between the write and the record of the step, the repeat reads the new text, gives `changed` false and records no old text: the step cannot tell its write from the write of a person. Use `title` and `body` as the truth.
- The read and the write are two calls, so a person can change the text between them. `expect_title` and `expect_body` narrow this window and do not close it. The forge has no write that tests the old text.
- A pull request that is merged or closed is refused. An item with no open pull request is refused. A pull request that another account wrote is refused by the write, and the old text is not recorded.
- `forbid_text` tests each line of the title and of the body, as for `pr_open`. With `failure = "return"` the redacted cause is the field `error`. `number` is 0 when the result holds no text.
- `load("@beehest//pull.star", "edit_pull")` loads `edit_pull(name, title, body, expect_title, expect_body, forbid_text)` from the library `lib/pull.star`. It calls `pr_edit` with `failure = "return"`, so a refused edit is the field `error` of the result.
- A run with no trusted claim writes nothing. A dry run shows the edit as done on the dry-run pull request and writes nothing. The step writes under the credential of the runner, and a token that cannot read its own login refuses the write.

#### `issue_edit`

`issue_edit(number, add, remove, milestone, copy_from, failure, forbid_text, name)` adds and removes labels and sets the milestone of an issue or a pull request of the repository of the project. It returns `number`, `changed`, `labels`, `milestone`, `added`, `removed`, `old_milestone` and `error`. The step writes through the forge of the project with the credential of the engine. It needs no `write(["gh", ...])` step. A project with no repository fails with `issue_edit needs a repository, and project <name> has no repository`.

- The call gives `add`, `remove`, `milestone` or `copy_from`. `number` alone changes nothing, so the check refuses it. `number` is the forge number of the target, and the target is the open pull request of the item when `number` is left out. The step takes a number of this repository only. A number of another repository is refused.
- `add` and `remove` are lists of label names. A name is compared without case. A label that is on the target already is not added. A label that is not on the target is not removed. A label in `add` and in `remove` is refused, and so is an empty name.
- `milestone` is the title of a milestone, open or closed. A title that equals the milestone of the target writes nothing. An empty title leaves the milestone alone, so a workflow cannot clear a milestone.
- `copy_from` is the number of an issue or a pull request of the repository. The step adds the labels of the source that the target lacks and sets the milestone of the source, unless `milestone` is given. It never removes a label. `copy_from` below 0 is refused, and 0 copies nothing.
- A label or a milestone that the repository lacks is refused, and the step makes no label. The step asks the forge to confirm every label to add and the milestone before the first write, so a refused call writes nothing.
- The step reads the labels and the milestone of the target first, and of the source when it has one. It writes the labels to add, then the labels to remove, then the milestone. A part with nothing to write makes no call.
- `labels` and `milestone` are the state of the target after the call. `added` and `removed` are the labels that this call wrote, in the spelling of the forge. `old_milestone` is the title that this call replaced. `changed` is true when this call wrote a part.
- After a crash between a write and the record of the step, the repeat reads the new state, gives `changed` false and records nothing in `added`, `removed` and `old_milestone`. Use `labels` and `milestone` as the truth.
- If a write fails after an earlier write went through, the error names the writes that went through. With `failure = "return"` the result keeps `added`, `removed` and `changed` next to the error. Otherwise the step fails and the error holds the same text, because a failed step records no result. The repeat writes the missing part only. The forge removes labels one at a time, so a failed removal can leave the labels before it removed.
- `forbid_text` tests each label to add and the title of the milestone. A label to remove writes no text and is not tested. With `failure = "return"` the redacted cause is the field `error`, and `number` is 0.
- A forge that cannot write labels and milestones fails the step with `ErrNoCapability` before any read. A run with no trusted claim writes nothing. A dry run shows the edit as done on the dry-run pull request, with `number` 1, and writes nothing.
- `load("@beehest//pull.star", "tag_pull")` loads `tag_pull(name, number, add, remove, milestone, copy_from, forbid_text)` from the library `lib/pull.star`. It calls `issue_edit` with `failure = "return"`, so a refused name is the field `error` of the result.
- The step does not check who wrote the target: a label and a milestone are triage, not text of the author. `pr_open` has no option for labels. A workflow calls `issue_edit(copy_from = N)` after `pr_open`, where `N` is a number that `pr_closing` returned.

#### `pr_read`

`pr_read(id, name)` reads the pull request of the item `id`, or of the item of the run when `id` is left out. It returns `found`, `number`, `state`, `head`, `draft`, `labels`, `author`, `assignees`, `reviewers`, `links` and `unread`.

- `id` is an item id, as `beehest run` takes it, such as `12` or `fix-login`. The call refuses any other text, such as `#12` or `+12`, before it reads. A dry run refuses it too, as the run does.

- The call finds the pull request as `preflight` does: the open one on the branch of the item, then an open one that names the item, then the merged one, then the newest closed one. An item with no pull request gives `found` false and empty lists.
- `head` is the commit at the tip of the pull request. `reviewers` lists the logins that reviewed the pull request or were asked to. `links` lists the issues that the body names with `Closes`, `Fixes`, `Resolves`, `Part of`, `Refs` or `Related`. Each link is a dict with `repo` and `number`. An empty `repo` is the repository of the pull request.
- A read that fails ends the step with an error. A pull request with no draft flag or no label list is refused, because a null would pass as a pull request that nothing holds. A pull request with no assignee list, or a body link whose number is not an int, is not refused: `unread` names what the read could not give, and `claim_stop` ends the step with an error when it has own logins to compare. `unread` is an empty list for a clean read.
- A project with no repository refuses the call. A build with no reader fails the call and names the fix.

#### `remote_branch`

`remote_branch(id, name)` reads the branch of the item on the remote and returns `branch`, `found`, `sha`, `held` and `unread`.

- `held` is true when the next run of the item starts with the commit `sha`: when the clone of the item has the branch of the item, that branch has the commit, and else the base has it. For the item of the run, the base is the base of the run. For another item, it is the base of the last run of that item, and the base branch of the project when it has no run. A `spawn` can then give it another base. A round item starts from its base alone.
- The call reads the branches of the remote once. The call makes the push repository of the project if it is missing, and only when the branch is there does it also make a missing clone of the project and fetch the base into that clone. It makes no clone of an item. When the branch is there and the free space is under `host.disk_floor_gb`, it makes no clone of the project, fetches nothing and gives `unread`.
- A remote that cannot be read gives `unread` true and `found` false. The run log says why, and the run goes on.
- The read is a recorded step. A run that passed this place with an earlier version of the engine keeps no read: it gets `found` false and records nothing. A project with no repository refuses the call. In a dry run, a branch that is found has `held` true.

#### `issue_assignees`

`issue_assignees(repo, number, name)` returns `assignees`: the logins that hold an issue. An empty `repo` is the repository of the project, and any other `repo` is read on that repository. `number` is 1 or more. A read that fails ends the step with an error that names the issue, and is never an issue that nobody holds. A forge that cannot read assignees refuses the call.

#### `pr_open`

`pr_open(title, base, body, parent, forbid_text, name)` opens the draft pull request of the item and returns `number`, `created` and `stack`.

- The branch of the item must be on the remote already.
- The forge looks for an open pull request on that branch first, and opens one only when there is none. A resume after a lost step record therefore opens no second pull request, and `created` is then false.
- A pull request whose head is in another repository, such as a fork, does not count, for the item and for `parent`. A forge that does not say which repository holds the head fails the step.
- The step reads the pull requests in every state, page by page. On Forgejo that read covers every pull request of the repository, and it fails when the repository has 5000 or more (100 pages of 50). Each step that finds the pull request of an item has this limit on Forgejo.
- The step needs a forge that implements `forge.Opener` (`CreatePR`, `LinkStack`). With a forge that does not, it fails with an error that says so.
- In a dry run it shows the dry-run pull request and writes nothing.

The call writes the body as given. The engine adds no closing line, and it does not read the base to change the text. The workflow writes the line it wants in `body`, such as `Closes #12` for a full fix and `Refs #12` for a part.

`body` is used only when the call opens the pull request. A pull request that exists already keeps its body, and the call writes nothing to it.

The call takes no argument `issue` and no argument `integration`. A call that passes one fails at the check, and the message names the form that the call takes.

The `parent` argument:

| Case | Result |
| --- | --- |
| The pull request of `parent` is open. | The new pull request is based on the branch of the parent and linked into its native stack with `gh stack link` (the pull requests go by address, on github.com). The first link of a stack passes `--base` with the base of the call. The call reads the base of the parent pull request before and after every link. If the base moved on a new stack, the call unstacks, checks that the stack is gone, sets the base back and links again with that base. A second move, a stack that stays after the unstack, or a move on a stack that already held other pull requests fails the step. The call then reads the stack id of both pull requests, and fails unless they show one non-empty id. `stack` holds the id. |
| The pull request of `parent` merged. | The base stays as given, and the call links nothing. |
| `parent` has no pull request. | An error. |

#### `pr_closing`

`pr_closing(item, pr, name)` reads the issues that a pull request closes. It returns `found`, `issues`, `forge` and `error`. `item` is the item of the run when it is empty.

- `pr` names the pull request by its number, such as the integration pull request of a round. A call with `item` and `pr` is refused, and so is a `pr` below zero. A pull request that is read by its number is `found` when the read succeeds. A read by number that fails, a pull request that is gone included, gives `found = False`, no issues and the cause in `error`. A build with no queue reader fails the call, and a dry run does not fake the read.
- `issues` is the sorted list of the references that the forge shows as closed by that pull request. An issue of another repository is a full reference, such as `other-org/other-repo#3`.
- An item with no pull request gives `found = False` and no issues.
- A project with no forge gives `forge = False`, `found = False` and no issues.
- A failed read of the pull request of an item ends the step with an error. The call never gives an empty set with `found = True` for a failed read.
- The read is a recorded step named `pr_closing:<name>#<n>`, so a resumed run replays the first answer. The dry run gives a pull request that closes no issue.

#### `earlier_reads`

`earlier_reads(kind, name, item, own_run)` returns `reads`, the recorded results of the earlier steps of one kind and name. The runs come newest first, and the steps of one run come newest first.

- `kind` is `pr_closing` or `wait`. Any other kind is refused with the list of the kinds. A read of `wait` has the fields `answer`, `answers`, `verified` and `timed_out` of the wait, and `title` and `body`: the text of the item that the run of the wait read at its start. Both are empty for a run that recorded no text. An issue can change after an answer, so compare them with `item.title` and `item.body` before you use the answer again.
- `item` is the item of the run when it is empty. The runs of that item are read, except the run that calls.
- With `own_run = True`, the earlier steps of the calling run come first.
- A step that failed is left out. A store that cannot be read ends the step with an error.
- The call reads the same store as `run_read`. It is a recorded step, so a resumed run replays the first reads.

#### The scope check

The scope check is a file of the remediation example. A workflow copies `examples/remediation/scope.star` into its folder and loads it with `load("//scope.star", "fix_scope", "hold_scope")`. It uses `pr_closing`, `earlier_reads` and `keep_issues`. A workflow that does not load it has no scope check.

- `fix_scope(name, item)` fixes the scope of an item at its first review. It takes the first read of the run or of an earlier run of the item. If there is none, it makes one `pr_closing` read. It returns `found`, `issues` and `off`. `off` is true for a project with no forge, and `beehest status` then shows `scope check off: the project has no forge`.
- `hold_scope(name, prs, run, own)` runs before `batch_merge`. For each member of `prs`, it reads the closing references and compares them with the first review of the item: `own`, the result of `fix_scope` in this run, for the item of the run, and the first review of an earlier run named `scope` for any other item. It returns `prs`, the members with the fields `kept` and `closing`, and `rejected`, the members that the owner did not allow.
- A new issue makes the run ask the owner. The question names the run, so `beehest answer` with the item `run` answers it. The answer form is `keep #N[, #N ...]`, or `keep owner/repo#N` for an issue of another repository. Any other answer rejects the member. The builtin `keep_issues(text)` reads that form, and the merge reads the same form to trust the `kept` list.
- The kept issues are read back from the owner waits of the earlier calls and runs, so a kept issue gets no second question. A kept issue stays kept when a later pull request no longer closes it.
- A member with no first read has nothing to compare, and the call reads nothing for it.

#### `pr_fetch`

`pr_fetch(pr, name)` fetches the head of the pull request with the number `pr` and returns `head`, its commit. The files of the item folder stay as they are.

- The engine runs the fetch. It reads `refs/pull/<pr>/head` from the remote of the project, so a fork head comes too. No workflow command runs it, and a command of a foreign run has no item folder.
- To read the files of the pull request, pass the head to an agent: `agent(edits = False, at = fetched.head, ...)`. After a `pr_fetch`, the engine refuses an agent call with `edits = False` and no `at`, in a dry run too. To read the item folder on purpose, pass `at = ""`.
- To test the pull request, pass the head to a gate: `gate(at = fetched.head)`. The engine makes a detached checkout at that commit. The key of the gate, the job on the build host, a reused green result and the result of the call all name that commit. If the clone on the build host lacks the commit, as it does for a fork, the job fetches it by its id. A `gate` that names another commit than the one it tested is an error.
- `command(at = fetched.head, ...)` runs a program in such a checkout, and so does a `gate` with `run`. The engine discards the checkout when the call ends, with every file that the program wrote there. A `command` with a host runs in a clone on that host. A `gate` with `run` and a host is refused, because its program gets no checkout. In a run that is pinned to a cluster with `credentials = "none"`, each program goes to a host, so a `gate` with no `run` or a `command` tests the pull request there.
- `at` of a `gate` has the rule of `at` of an `agent`: only a `head` that a `pr_fetch` of the same run returned. A `command` also takes the `head` of a `gate` of the same run. After a `pr_fetch`, the engine refuses a `gate` and a `command` with no `at`, in a dry run too. To use the item folder on purpose, pass `at = ""`.
- The fetch runs with the git hooks off. The head is also the ref `refs/remotes/origin/pr-<pr>` of the clone and of the item folder.
- A `pr` below 1 is refused before any fetch.
- In a run that is not pinned to a build host with `credentials = "none"`, the call reads who wrote the pull request before the fetch. It fetches only a pull request of the owner. A pull request of another account and a failed read end the step with an error, and nothing is fetched. See [trust](trust.md).
- The fetch is a recorded step, so a resumed run replays the first head and does not judge the author again.
- A pull request that the remote lacks ends the step with an error.

#### `pr_state`

`pr_state(pr, name)` reads the state of the pull request with the number `pr` and returns `state`: `OPEN`, `CLOSED` or `MERGED`.

- The call reads that number. It looks no pull request up by the branch of the item, so a pull request of another author on any branch and any base reads the same.
- A `pr` below 1 is refused before any read. So is a project with no repository.
- The read is a recorded step, so a resumed run replays the first state.
- A read that fails ends the step with an error. A project with no forge cannot show a state, which is an error too.
- A build with no queue reader fails the call. A dry run reads an empty queue: no open item, no open pull request, and a pull request or an issue reads as open.

#### `issue_state`

`issue_state(number, name)` reads the state of the issue with the number `number` and returns `state`, `found` and `error`. `state` is `OPEN` or `CLOSED`, and `error` is empty for a read that gave a state.

- A project whose tracker is not GitHub has no issue numbers. The call then reads nothing and returns `found` False, an empty `state` and an empty `error`.
- A `number` below 1 is refused before any read.
- The read is a recorded step named `issue_state:<name>#<n>`, so a resumed run replays the first state.
- A read that fails returns `found` False, an empty `state`, and the cause in `error`. An issue that does not exist is a failed read. So is an answer that is neither `OPEN` nor `CLOSED`. The call never gives a guessed state, and the caller decides: `issue_audit` of the batch library makes it a finding.
- A read that the end of the run stops ends the step with an error.
- A build with no queue reader fails the call. A dry run reads an empty queue: no open item, no open pull request, and a pull request or an issue reads as open.

#### `base_fetch`

`base_fetch(base, name)` fetches the branch `base` of the remote into the worktree of the item and returns `fetched`. The steps after it read the branch as `origin/<base>`.

- `fetched` is false when `base` is the base of the item, which the first step of the run fetched. The call then fetches nothing.
- From the call on, a file that comes unchanged from `base` is no change of an agent (see `allow_paths` in `agent-runs.md`).
- The fetch is a recorded step named `base_fetch:<name>#<n>`. A resumed run does not fetch again and keeps the `origin/<base>` that it read.
- The call makes the worktree of the item when it has none. A worktree that cannot be made, and a fetch that fails, end the step with an error.
- A round item reads only the base of its round, and any other `base` is refused.
- A run that passed this place with an engine that has no `base_fetch` goes on with no fetch and gets `fetched` false.
- A project with no repository refuses the call.

#### `base_tip`

`base_tip(base, members, name)` reads the tip commit of the branch `base` on the forge and returns `commit`, `tree`, the tree of that commit, and `refused`.

- The call makes the worktree of the item when it has none, then fetches the branches of the remote into it before it reads the tree. A worktree that cannot be made ends the step with an error.
- An empty `base` is refused before any read.
- `members` lists the item ids of the pull requests that the run folds onto the tip. A call with no `members` or with None is refused. A run that folds no pull request passes `members = []`. The call reads who wrote the pull request of each one before it fetches the branches. `refused` lists, as `struct(item, reason)`, each member whose pull request another account wrote, that has no pull request, or whose author cannot be read. A run that is pinned to a build host with `credentials = "none"` refuses no member. See [trust](trust.md).
- The call does not keep a refused member out of the worktree by itself: the workflow leaves it out of the union, as `batch_merge` does.
- The read is a recorded step named `base_tip:<name>#<n>`, so a resumed run replays the first tip and the first judgement.
- A read that fails ends the step with an error. A branch that is not there is a failed read, and so is a tip with no commit. The call never gives an empty tip.
- A build with no batch host fails the call. A dry run answers from a fixed value and writes nothing.

#### `landing_proof`

`landing_proof(base, start, end, landed, name)` checks on the forge that each landed member is on the base, and returns `unproven`: one `struct(item, reason)` for each member that it cannot show there.

- `start` and `end` are the tips of `base` before and after the landing, each a `struct(commit, tree)` as `base_tip` returns it. `landed` is a list of `struct(item, head)`.
- A member is proven when its head is in the history of the base, or when the vehicle commit from `start` to `end` holds its change.
- An empty `landed` list reads nothing and returns an empty `unproven` list.
- The read is a recorded step named `landing_proof:<name>#<n>`, so a resumed run replays the first answer.
- A read that fails ends the step with an error. A tip or a member that is not a struct with its text fields fails before any read.
- A build with no batch host fails the call. A dry run answers from a fixed value and writes nothing.

#### `push`

`push(branch, head, expect, name)` pushes the commit `head` of the clone of the project to `branch` on the remote and returns `head` and `branch`. The engine process runs the push, so an agent step in a sandbox needs no credential: the workflow calls `push` after each agent step that commits.

- The push runs no setting that an agent can write. An agent whose worktree shares the clone can write the git config of the clone, so the push never runs in the clone. It runs in the push repository of the project, a bare repository that the engine makes on the first push and keeps, at `push/<project>.git` in an owner-only folder of the state folder. That repository has no template and no hooks.
- The push carries only objects of the clone folder. The engine copies `head` into the push repository with `git fetch --upload-pack`, and git runs `beehest` as upload-pack. That program runs `git upload-pack` under the sandbox enforcer of the project (`sandbox_enforcer`). It reads the clone folder and what git needs to start, and nothing else: the git program, its exec path (`git --exec-path`) and the libraries that it loads, each with its links resolved. On macOS the libraries come from the load commands of the program, and the frameworks and the shared cache of the system are read too. On Linux the dynamic linker that git names lists them (`--list`, what `ldd` runs), by its path, so no search path plays a part; the file in which the linker finds its library folders (`/etc/ld.so.cache` for glibc, `/etc/ld-musl-<arch>.path` for musl) is read too. A linker named by a link is read as its file, and one named by a relative path is refused. A static git reads no library. No system folder such as `/usr`, `/etc` or `/opt` is read whole. The copy writes the null device only, reads no system git config, and opens no network. A head that needs an object from outside the clone folder, through a list of other object stores, a link, or a git folder that the agent replaced, fails the copy, and nothing is pushed. The copy runs under the lock of the clone, and a later push fetches only the new objects.
- When no sandbox enforcer can run on the machine, or the read set of git cannot be found, every push is refused, and the error names the reason. On macOS, the git that the push finds must not be the Apple shim in `/usr/bin`, which the enforcer refuses, and it must load no library by a name relative to a program (`@rpath`).
- The remote is the address that the engine read: the `source` of the project, or else the clone address of its forge. It is never a remote name, so no remote, push address, address rewrite, ssh command or credential helper in the clone config applies.
- Every other git call that reaches the remote runs the same way, in the push repository and to the same address. The refresh of a worktree fetches the base there. The tip of a batch fetches every branch there, and the tags that point into them. Each then copies what it fetched into the clone. The release reads the branches of the remote there before it removes a worktree.
- Every other git call of the engine in the clone or a worktree is local: it allows the file transport only (`GIT_ALLOW_PROTOCOL=file`) and fetches no missing object from a promisor remote (`GIT_NO_LAZY_FETCH=1`). Git 2.45 and later and the 2024-05 security releases from 2.39.4 on honor the second variable. No git config overrides either, so no remote, transport or promisor in the clone config can make a local call fetch or push. Only the first clone and the calls in the push repository reach the remote.
- Every git call of the engine in the clone or a worktree names its repository from the engine layout, never from the `.git` file of the worktree or the `commondir` file of its record, and runs only when every key of the clone config is on the allow list. The release removes a worktree from the clone whose records hold it. The rules are in docs/design/sandbox.md, The git of the engine.
- On an unpatched git older than 2.45, a file promisor in the clone config still fetches lazily, so an upload-pack program that the clone config names can run as the owner (the class of #727); no promisor reaches the network.
- The push runs `git push --no-verify --force-with-lease=refs/heads/<branch>:<expect> <remote> <head>:refs/heads/<branch>` with the hooks off and no terminal prompt. With an empty `expect`, the push has no lease and git takes only a new branch or a fast forward. In a run from `beehest fork`, a refused push is tried again with a lease on a commit that a run of the item pushed.
- The run must hold a trusted claim on the item. A run that lost its claim pushes nothing and stops with the loss, and a loss during the push stops the push.
- A branch already at `head` is no error. A replay after a crash between the push and its step record therefore passes, whatever its lease. A resume after the step record reads the record and pushes nothing.
- A branch that moved since the lease is refused with an error that names the branch, and the item stops.
- An empty `branch` or `head` is refused before the push. So is a project with no clone, and a project with no `source` and no forge, which pushes nothing. A project with a `source` and no forge pushes to its `source`.
- In a dry run the push writes nothing and returns `head` and `branch`.

#### `ci_sweep`

`ci_sweep(branch, kind, tip, gate_green, name)` makes Actions run once for each batch. It returns `cancelled` and `rerun`, the ids of the runs that it cancelled and the ids of the runs that it started again, and `error`. The call does nothing for a project that does not set `vars.ci_once` to true.

- `kind` is `"lane"`, `"integration"` or `"trunk"`. A lane is every head branch that is neither the integration branch nor the trunk. The engine never cancels a run of the trunk.
- On a lane, each run that is queued or in progress is cancelled.
- On the integration branch, an active run at another commit than `tip` is cancelled, and an active run at `tip` is cancelled until `gate_green` is true. `tip` is needed.
- When `gate_green` is true, the newest cancelled run at `tip` of each workflow whose runs at `tip` are all cancelled is started again once. A workflow with another run at `tip` is not started again.
- A repository with no active workflow has nothing to sweep, and the call reads no run.
- A run can end before the call cancels it. The call then reads the runs again and goes on.
- The call reads the runs that have not ended, and on an integration branch also the runs at `tip`. It reads no other ended run, so a long history does not stop it.
- The call touches only a run that a push or a pull request of this repository started. It leaves a run of a fork and a run of any other event.
- On an integration branch the call reads the tip again. When the branch moved past `tip`, it cancels only the runs of other commits than the new tip, and it starts no run again.
- The call refuses the trunk for every `kind`.
- A failed read or write of the forge does not end the step. The call puts it in `error` and returns what it did. The remediation example prints it and goes on.
- `error` is never a CI result. After a failed rerun, the canceled run at the tip still ends the wait of `ci_wait` as a red CI. When the sweep did start a run again, the wait reads canceled checks again and takes them as red at its last read only.
- A red Actions result at the tip still holds the merge of the integration branch into the trunk. Under `ci_once`, the Actions checks do not count in a lane merge into the integration branch. Every other check and commit status counts. The `beehest/gate` and `beehest/review` statuses are the proof.
- The remediation example refuses `vars.ci_once` true at the start when the round lands on the trunk (`vars.round.base` is the trunk). A lane merge into the trunk needs the Actions runs that `ci_once` cancels. Set `vars.round.base` to an integration branch.
- The remediation example passes `gate_green` true when the landing proof of the batch leaves no merged member unproven. It sweeps the sync branch of the round as a lane, and each merged lane again after the merge. With `vars.ci_once` true and `vars.ci_wait` set, a lane reads no CI. The round waits for the CI of the integration pull request after a landing, and a red CI ends the run with a REFUSE. The wait takes no result of another commit: it reads on until the pull request shows the landed commit, and ends with a REFUSE when it never does. A newer commit on the round branch during the wait ends in the same REFUSE. After each batch the round writes the body of that pull request before a check of the batch stops the run. The write keeps the text that a person added to the body. If the write fails too, the run ends with the finding of the check and then the cause of the failed write.
- A forge that has no workflow runs ability gives an error of the step. A project with `vars.ci_once` true and such a forge is refused at the start.
- The run must hold a trusted claim on the item, as for `push`. In a dry run the call finds no workflow and writes nothing.

#### `push_tag`

`push_tag(tag, head, name)` pushes a lightweight tag `tag` at the commit `head` of the clone of the project to the remote and returns `tag` and `head`. The tag is a name with no `refs/tags/` prefix. The engine process runs the push by the same path as `push`: the copy of `head` into the push repository, the allow list of that repository, and the credential of the project.

- The push runs `git push --no-verify <remote> <head>:refs/tags/<tag>`. It carries no `--force`, no `--force-with-lease` and no leading `+`, so git refuses to move a tag. Git is the lease: there is no read of the remote and no compare in the engine.
- A tag that is at `head` already is no error. A replay after a crash between the push and its step record therefore passes. A resume after the step record reads the record and pushes nothing.
- A tag at another commit is refused with an error that names the tag, and the tag on the remote stays. Push another tag.
- The tag is lightweight. An annotated tag object holds a time, so a replay would make another object and git would refuse it. A remote tag that is annotated is refused, as git refuses it.
- Git refuses a tag name that is not valid, such as an empty name or a name with two dots, a colon or a space. The push then writes no ref. No name reaches a branch.
- The run must hold a trusted claim on the item, as for `push`. A pin of a pending merge is about a branch and does not refuse a tag. A fork run has no rule for tags.
- An empty `tag` is refused before the push. So is a `head` that is not a full 40-character commit id of lower-case hexadecimal digits: a branch name, a ref name and a short id are refused, as for `pr_review`. The check runs in `beehest check workflow` for a literal and again at run time for a computed value. So is a project with no clone, and a project with no `source` and no forge. The writer credential needs the right to create tags, and a tag rule of the forge refuses the push with the text of the forge.
- In a dry run the push writes nothing and returns `tag` and `head`.

#### Forge writes of a round

`round_sync(base, trunk, name)`, `round_land(pr, head, base_tip, name)`, `round_cut(old, new, pr, trunk, name)`, `integration_pull(base, into, pr, title, failure, forbid_text, name)` and `pr_take(pr, me, idle, grace, step, name)` are the writes of a round to the forge. The engine runs each one as the writer role of the project. A command step runs as the owner, so none of these is a command.

- The engine process runs the write with the credentials of the writer role (`credentials`). The step passes no token, and no program of the workflow folder runs. A project with no credentials runs the write with the login of the owner, as `pr_open` does.
- The run must hold a trusted claim on the item. A run that lost its claim writes nothing and stops with the loss.
- `round_sync` returns `state`, which is `current`, `synced`, `conflict` or `refused`, with `branch`, `source`, `number`, `head`, `base_tip` and `reason` set as the state needs them, and the empty text or 0 for the others. It opens the sync pull request with the `pr_label` of the project.
- `round_land` returns the same fields. Its `state` is `landed`, `stale` or `head-moved`. A stale or moved landing merges nothing, and the workflow decides what the round does next.
- `round_cut` returns `lines`. A cut that the step refuses (the integration pull request is not merged, or a branch is in the way) ends the item with those lines and the code 2.
- `integration_pull` finds the integration pull request, or opens it with the `pr_label` of the project, and writes its body. The body does not copy a title that matches a pattern of `forbid_text`: its row says `(title not copied)`. The body lists a `- Closes #N` line for each issue that a closing line of a merged pull request closes. A closing line is a line of a paragraph or of a list item that starts with a closing keyword. A line in a code block, a quote block, a heading, an HTML block or a comment is no closing line, so to close an issue, write `Closes #N` at the start of a line, after an empty line. A body of more than 65,536 characters, the limit of GitHub, gives no closing line: each issue that a closing keyword in it names gets a `Refs` line. Each other issue gets a `- Refs #N` line: one that a `Refs`, `Addresses` or `Part of` line names, and the issue of a branch whose name is its number. A pull request that a later `Reverts #M` line takes out gives no line; a `Reverts owner/repo#M` line counts only when it names the repository of the project. A write keeps each line of the body that the step does not write. Under a heading that the step writes, up to the next heading, a row of the table and a line that starts with `- Closes` or `- Refs` and an issue belong to the step, also when a person changed them. When a person changes a heading that the step writes, the old list under it stays as their text, with each `Closes` line of a reverted member. A `pr` above 0 names the pull request. `title` is text with the placeholder `{count}`: the step writes it with the count of merged pull requests (syncs excluded) after the body, and overwrites a title that was edited by hand. With no `title`, the step never writes a title. It returns `number`, `state` and `error`. With `failure = "return"`, a write that the forge refuses gives its cause in `error` and does not stop the item. If no pull request exists and the round branch has no commit that the trunk lacks, the step opens none and returns `number` 0 and `state` `EMPTY`. If the branch is not on the remote, or the forge cannot read it, the step ends the item with a refusal and opens none.
- `pr_take` runs one step of the takeover of a pull request of somebody else. `step` is `apply` (post the notice) or `take` (take the pull request). `idle` and `grace` are numbers of hours. A refusal of a rule or a guard ends the item with the lines of the step and the exit code 2. It returns `code`, `lines` and `pr`, the pull request that the call asked for. The `code` is 2 for a guard and 3 for a rule. A pull request that another open run of the engine holds by a take (a `pr_take` step with the code 0 for the same number, in any step) is a guard: the call is refused, names the item of that run, and writes nothing. When two runs hold it, the run with the oldest record keeps it. The grace period keeps the exclusion: two runs that both reach the take inside the grace window can both pass, because a record that is not yet committed cannot be read.
- A write that the forge refuses ends the item with the error as its lines and the code 2, as a refusal of the tool does. The loss of the claim and the end of the run are not answers of the forge: they fail the run.
- A call checks its arguments before any write. `round_land`, `round_cut` and `pr_take` take a `pr` above 0. `round_cut` takes an `old` that is not empty and a `new` that ends in a Roman numeral after a dash. `pr_take` takes a `step` of `apply` or `take`. Each refusal names the argument.
- A build with no round writer fails the call. A forge that lacks the write that a step needs ends the item with an error that names the write. A dry run shows each write as done and writes nothing.

#### `pr_feedback`

`pr_feedback(name, pr, authors, bots, state)` reads the review threads and the reviews of the pull request `pr` of the project, or of the pull request of the item when `pr` is left out or is 0. It returns `found`, `number`, `threads`, `reviews`, `omitted` and `unresolved`. Every list is empty, never null.

- A thread has `id`, `resolved`, `path`, `line`, `url`, `author`, `bot`, `foreign`, `more` and `comments`. `author`, `bot`, `foreign` and `url` are those of the first comment. A comment has `author`, `bot`, `foreign`, `text`, `url` and `created_at`. Pass `id` to `pr_thread_resolve`.
- A thread that the forge gives no path has `path` empty. A thread that the forge gives no line, such as an outdated thread or a comment on a file, has `line` 0: the line is 0 when the forge names no line.
- A thread of more than 100 comments holds the first 100, and `more` is true. The read is not refused for it.
- A review has `author`, `bot`, `foreign`, `state`, `commit`, `text` and `submitted_at`. A review with no text has an empty `text`.
- `state` is `"unresolved"` (the default), `"resolved"` or `"all"`. `authors` is a list of logins. The call compares a login without letter case and without a trailing `[bot]`, so one name works for threads and for reviews.
- A thread stays when its `state` matches and its first comment passes the author rule. With `authors` empty, every author passes. With `authors` set, only a listed login passes. With `bots` false, a bot login is dropped unless `authors` lists it. `bots` is true by default, because the merge counts the threads of a bot.
- `omitted` is the number of threads that the filter dropped. `unresolved` is the number of unresolved threads of the whole pull request, without the threads that [`merge_holders`](trust.md#whose-reviews-hold-a-merge) sets aside. It is the number that the merge counts.
- `bot` is true when the forge types the author as a bot, or when the login ends in `[bot]`. Forgejo has no bot type, so only the suffix counts there.
- When the run may not hold foreign text, `text` is empty on each foreign comment and each foreign review (see [trust](trust.md)). Forgejo prints no association, so on such a run a comment and a review from Forgejo have no text, except a review with which the owner approved and the rows of an account in `trusted_authors`.
- A pull request with more than 100 threads is refused, never cut. A forge that fails the read fails the step. An item with no pull request gives `found` false and empty lists.
- The read is a recorded step, so a resumed run replays the first answer. A dry run reads nothing and returns `found` false.

#### `pr_thread_resolve`

`pr_thread_resolve(thread, name, pr, failure)` resolves one review thread of the pull request `pr` of the project, or of the pull request of the item when `pr` is left out or is 0. `thread` is an `id` that `pr_feedback` gave. It returns `number`, `resolved`, `changed` and `error`.

- The step resolves the thread under the credential of the runner. A thread that is already resolved gives `resolved` true and `changed` false, and the step writes nothing.
- An id that is no thread of the pull request is refused, and the step writes nothing.
- `resolved` is the state of the thread after the call. `changed` says what this call wrote. After a crash between the write and the record of the step, the thread is read resolved on the replay, and `changed` is false: the step cannot tell its own write from the write of a person. Use `resolved` as the truth.
- With `failure = "return"` the redacted cause is the field `error`, and `number` is 0.
- A forge without the ability `resolving review threads` fails the step with `ErrNoCapability`. `pr_feedback` still works there.
- A run with no trusted claim writes nothing, as for `pr_comment`. A dry run shows the thread as resolved and writes nothing.
- The read is a recorded step, so a resumed run returns the first answer and writes once.

#### `pr_checks`

`pr_checks(name, pr, require)` reads the checks and the commit statuses of the head of the pull request `pr` of the project, or of the pull request of the item when `pr` is left out or is 0. It returns `number`, `head`, `state`, `moved`, `total`, `passed`, `failed`, `pending`, `skipped`, `missing` and `checks`. `missing` and `checks` are lists, never null.

- `checks` lists every check. A check is a struct with `name`, `workflow`, `state`, `conclusion`, `link` and `engine`. `state` is `pass`, `fail`, `pending`, `skipping` or `cancel`, the same words on every forge. `conclusion` is the raw text of the forge, such as `SUCCESS` or `failure`.
- `engine` is true for a status that the engine posts itself, `beehest/gate` and `beehest/review`. The engine posts `beehest/gate` as pending while its own gate runs, so a workflow that waited for it inside the gate would wait for itself. A listed check with `engine` true is not counted in `total`, `passed`, `failed`, `pending` or `skipped`, and it has no effect on `state`. Test `engine` to tell the engine statuses from the CI.
- A row is a status of the engine only when the row itself is a bare commit status that the account of the writer role of the project posted. The decision is made for each row, not for each name. A check run names a workflow or a link, and the statuses of the engine name neither, so a check run is never the engine's own, whatever its name. The call reads the newest status of each engine name on the head, and a bare row is the engine's own when that status has the writer account as its creator. A row with an engine name from any other account, or a check run with that name, counts like any check, and a failing one makes `state` a failure, even when the writer also posted a status with that name. Where the project has no writer role, or the forge cannot read statuses or its own login, the call has no poster and the name alone decides. The row is then matched by name only, and a check that another account names `beehest/gate` is hidden from the count.
- A canceled run of another event than the pull request is listed in `checks` and is not counted when a `pull_request` run of the same check passed, or when the forge does not require it and the head has a run of the pull request. A `pull_request_target` run starts neither case. A run that this rule would leave out is counted all the same when its job reached its time limit: its state is `fail`, although GitHub reports it as canceled. The same holds when its annotations cannot be read. A failed or running check of any event counts. A name in `require` is always required. [The merge](merge.md#checks) applies the same rule.
- An engine row never satisfies `require`. A name that only an engine row has is in `missing`.
- `state` of the result is `pending` when `moved` is true, else `failure` when `failed` is above 0, else `pending` when `pending` is above 0, `missing` is not empty, `total` is 0 or every counted check is skipped, else `success`. A failure outranks a pending check, so a fix loop starts at the first failure. `failed` counts `fail` and `cancel`.
- `require` is a list of check names that must be present. `missing` lists each name that no counted check has, and each name whose counted checks are all skipped. One check of the name that ran is enough, because a workflow can skip one of two jobs with the same name. A name that is missing leaves `state` pending, because CI posts its checks a few seconds after a push.
- `head` is the commit that the read judged. `moved` is true when the head of the pull request after the read of the checks is another commit. The checks then belong to an older head, so `state` is `pending`, and the next read judges the new head.
- A pull request with only skipped checks is `pending` with `passed` 0, because no check ran on the head. A workflow that skips the jobs of a draft gives such a head. In a project with [`vars.allow_no_checks`](configuration.md) true, it is a `success` with `passed` 0. That setting changes neither `missing` nor a head with `total` 0. The forge counts a skipped required check as passed. beehest does not, because a skipped check judged nothing.
- The call reads once and never waits. A workflow waits with a loop of `pr_checks` and `sleep`. Each read of one name records its own step, `pr_checks:ci#1`, `pr_checks:ci#2` and so on, and each `sleep` is durable, so a run that stops in the loop continues at the next step:

```
for i in range(40):
    r = pr_checks(name = "ci")
    if r.state != "pending":
        break
    sleep("3m", name = "ci-wait")
if r.state == "failure":
    failing = [c for c in r.checks if c.state not in ["pass", "pending", "skipping"] and not c.engine]
```

- `pr_checks` refuses a project with no repository and an item with no pull request, unless the call gives `pr`. A read that fails ends the run, never an empty list. A project with no forge is an error.
- When the pull request is foreign and the run may not hold foreign text, `name`, `workflow`, `link` and `conclusion` of each check are empty (see [trust](trust.md)). `state`, `engine`, the counts and `head` stay.
- `load("@beehest//pull.star", "pull_checks")` loads `pull_checks(name, pr, require)` from the library `lib/pull.star`. It calls `pr_checks` once and returns the result.
- The read is a recorded step, so a resumed run replays the first answer. A dry run reads nothing and shows pull request 1 with one counted check named `ci` that passed.

#### `pr_history`

`pr_history(name, item)` reads the pull requests of the item of the run, or of the item that `item` names, in every state and returns `pulls`. Each has `number`, `title`, `state`, `branch`, `base`, `merged_at`, `closing_comment` and `foreign`. `foreign` is true when another account than the owner wrote the pull request. The `title` of a foreign pull request is empty. So is its `branch`, except the branch of the item that the call reads, which the caller already knows. The `branch` is always empty for a pull request whose head is in another repository, such as a fork: that branch is not the branch of an item, whatever its name is. A forge that does not say which repository holds the head fails the read. A `closing_comment` that another account wrote is empty too. A run that may hold foreign text gets all of them (see [trust](trust.md)).

- The forge lists the pull requests on the branch of the item. For an item that is an issue number, it also lists the pull requests whose title or body names `#N`, and keeps those that name it as a whole word. The two lists join by number.
- `closing_comment` is the body of the last comment made at or before the close of a closed or merged pull request. A comment after the close does not count. It is empty for an open one and for one with no comment until its close.
- A closed or merged pull request with no valid close time, or a comment with no valid time, fails the read: the call does not guess which comment explains the close.
- A list that reaches its limit is refused, so the call never returns a cut list. A project with no forge has none. A project with no repository is refused.
- The read is a recorded step, so a resumed run replays the first list.
- A read that fails ends the run with an error: no later step works from a guess.
- A dry run shows an item with no pull request.

A sandboxed agent holds no forge tool and no credential. The workflow passes `pulls` to the agent through the `data` keyword, and the prompt reads the data file.

#### Closing keywords in posted text

The engine has no closing-keyword rule for `pr_comment` and `pr_open`. A workflow that wants one passes the keywords in `forbid_text`, and the refusal is the one of every other `forbid_text` pattern. `examples/remediation/workflow.star` keeps the list in `CLOSING_KEYWORDS` and adds it to `forbid_text` of `pr_comment` for a base that is not the trunk (`project.base_branch`). The body of a pull request holds its closing line, `Closes #N`, on every base. So `pr_open`, `pr_edit` and `merge` get only `NAMED_CLOSING_KEYWORDS` for such a base, which forbids a keyword with an issue of a named repository. The example refuses each other closing keyword in the words before it writes them.

`forbid_text` tests one line at a time, so a keyword and its number on two lines is not seen. The merge guard reads the commit messages with the grammar that sees it.

### `forbid_text` on public text

The four steps that post public text (`item_create`, `item_comment`, `pr_comment` and `pr_open`) take an optional `forbid_text`, a list of RE2 patterns. It has the same meaning as the `forbid_text` of `merge`.

- The call tests each line of the text it posts with the matcher of the merge: the title and the body of `item_create` and `pr_open`, and the text of a comment. A line that matches refuses the step before the post.
- The match is per line, as in `merge`, so a pattern such as `^$` matches any blank line.
- The refusal names the argument and the position of the pattern in the list, counted from 1. It holds neither the pattern nor the text, because a pattern can be a private name.
- Each call sets its own patterns, so core holds no word list. A call that leaves `forbid_text` out posts without a scan.
- `beehest check workflow` refuses a `forbid_text` literal that is not a list of RE2 strings, on these four steps and on `merge`.
- The setting changes no recorded output, so the version of the step records stays the same.

### Build host builtins

#### `host_up`

`host_up(name, host)` launches the build host of the project when it is absent. It returns `started`, true only when this call launched it, and `host`, the cluster that the call used. A project with a table of host sizes leaves the launch to the first gate, and the result then has `started` false and `deferred` true.

- The optional `host` names one of the hosts that `build_host` of the project declares. Any other name is refused before a host is built. An empty `host` gives the first declared host.
- The step records the cluster, so a replay returns the first choice.
- A gate, its key and a `command` call with a `host` run on that recorded cluster. A run that did not call `host_up` uses the first declared host.
- A project with no host, and a build with no host keeper, start nothing and give `started` false.
- The start is a recorded step, so a replay of a recorded start does not launch again. A crash after the launch and before the record is not covered today: the repeat finds the host up and gives `started` false, so `host_teardown` does not stop it. A crash during the launch fails the repeat, because the host is in a launching state. A later change fixes both cases.
- A pass of a round that asks `host_up` after an earlier pass of the same chain asked it gets the answer of the engine, with `started` false, and the call starts nothing. The row of the pass holds that answer, and the engine writes it when a pass asks for the next pass. A call that names another cluster than the row starts that cluster.
- The example calls `host_up` first in the round, with the `build_host` of the project file.

`host_up` reads the host first:

| Host state | Result |
| --- | --- |
| Up | Left alone. |
| Absent | Launched with `host.idle_minutes` and `host.max_run`. |
| A failed read, a failed launch, or any other state (draining, stopped, unknown) | The step ends with an error that names the state. |

#### `host_teardown`

`host_teardown(name)` stops the build host of the project after it banks the work on it, and returns `down` and `reason`.

- The call stops the cluster that `host_up` recorded, unless its own optional `host` names another.
- It stops only a host that the chain launched: a `host_up` or a gate of the same run, or of an earlier pass of the same chain of passes. Otherwise it gives `down` false and a reason, and stops nothing. A host that another run launched is never stopped.
- A run that asked for a next pass and ended with no error stops nothing: `down` is false, and the reason says that the round goes on. The pass that ends the chain stops the host. The chain ends with the last pass, a wait, the pass bound, a stop on a code, or an error.
- A canceled pass runs no `finish`, so it leaves the host to the idle watchdog.
- A host that cannot bank its work stays up: `down` is false and `reason` says why, so the workflow can report it.
- A project with no host block, or a provider with no teardown, also gives `down` false with the reason.
- A build with no host stopper fails the call.
- A stop deletes the host, so use `host_teardown` only for one item on the host.
- Two runs that start together can both report `started`, and then both stop the host. Teardown for a shared host is not done.
- On SkyPilot, a crash after the delete and before the record is not covered today: the repeat cannot read the work root of the deleted cluster, and it gives `down` false with a reason. A later change makes a missing host count as down. On ssh and Slurm the repeat is safe.
- The example calls it in `finish`.

### `preflight`

`preflight(head, base, id, name, stacked_on)` reads the pull request of the item `id`, or of the item of the run when `id` is left out. It returns `ok`, `stop`, `code` and `reason`. `id` is an item id, as for `pr_read`; the call refuses any other text before it reads.

It checks, in this order:

1. Merged or closed.
2. The head branch.
3. The expected head.
4. The expected base.

The claim stops are not in `preflight`. The library function `claim_stop` holds them, and a workflow calls it after `preflight`. A call of `preflight` with the argument `hold`, `own` or `own_draft` is refused, by `beehest check workflow` and by the run, with a message that names `claim_stop`.

- A keyword that the call leaves out checks nothing of its kind. An item with no pull request passes.
- A stop is a result and not an error, so the workflow decides what to do with it. `code` is the exit code of the stop.
- A stop also goes into the `stopped` field of the result of the run (step, exit code and reason).
- A read that fails ends the step with an error. A build with no preflight reader fails the call.
- The verdict is a recorded step, so a resumed run replays the first verdict and does not read the forge again.
- When a branch has many closed pull requests, the call reads the newest one.
- When the call has a `base`, only a merged pull request into that base stops the item. A merged pull request into another branch is not the pull request of the item, so an item can run again on a newer integration branch. The recovery text of a merged stop names `base`. A call with no `base` finds a merged pull request into any branch and names the base of that pull request.
- The lookup of an open or closed pull request has no base filter.
- `stacked_on` names the branch of the open parent of a stacked pull request. With it, a pull request passes the check of the base on that branch and on `base`, because the forge moves it to `base` when the parent merges. A merged pull request into either branch stops the item. The call reads `stacked_on` only with `base`.

#### Mentions in other pull requests

If no open pull request has the item as its head branch, the call searches the open pull requests for one that names the item in its title or body.

- Any `#N` mention in an open pull request counts, as in "Closes #7", "see #7" or "follow-up to #7". A passing mention makes the item not free, which is the safe direction.
- Such a pull request is the pull request of the item for `preflight`, `pr_read` and `claim_stop`, and it outranks a merged or closed pull request on the branch.
- A search that fails ends the step with an error.

#### `claim_stop`

`claim_stop` is a function of the library: `load("@beehest//claims.star", "claim_stop")`. `claim_stop(name, id, hold, own, own_draft)` reads the pull request of the item with `pr_read` and returns `ok`, `stop`, `code` and `reason`, as `preflight` does. It checks, in this order:

1. The assignees. A login that is not in `own["logins"]` and holds the pull request, or an issue that the pull request body links, gives ASSIGNED, exit code 11. The call reads each link with `issue_assignees`. The reason names the holder and ends with `knows=yes` or `knows=no`. The value is `yes` only when the holder opened the pull request or reviews it.
2. The author. An open pull request by a login that is not in `own["logins"]` gives CLAIMED, exit code 10.
3. The `hold` label gives HELD, exit code 9. An empty `hold` holds nothing.
4. The branch of the item on the remote, when `own` has logins and `own_draft` is 0. The call reads it with `remote_branch`. A branch with commits that a new run does not start with stops the item: DRAFT, exit code 8, under a draft, and BRANCH, exit code 13, else. The reason names the branch, its last commit and the pull request on it, and says in words how to keep the commits and start again. It gives no command. A new run cannot start from those commits, so the owner finishes them by hand or sets them aside. A draft on the tip of the branch is no stop when a new run starts with that commit. A remote that cannot be read is no stop, and the push at the end of the run refuses such a branch.
5. A draft gives DRAFT, exit code 8. `own_draft` is the number of a draft that the run opened itself, and that one draft is no stop. A call that leaves it out stops at every draft, except the draft of item 4. The value must be a whole number of 0 or more. The loop of the example passes the number that `pr_open` returned, so a draft with another number still stops the loop. The child run returns that number as the field `pr` of its value, and the batch intake of the round passes it, because the pull request stays a draft until the merge marks it ready.

An empty `own` checks no assignee and no author.

- A workflow calls `preflight` first and `claim_stop` only when `preflight` passes, so a merged or closed pull request, a gone branch, a moved head and a changed base outrank every claim stop.
- A pull request that is not open gives a clear result. An item with no pull request gives a clear result too, unless its branch stops it.
- A read that fails, or a read with no draft flag or label list, ends the step with an error. A failed read is not a clean item. With `own` logins set, a read with no assignee list or with a body link that is not an int ends the step with an error too.
- A clear result has the reason `OK: #<number> is unchanged in every respect this checks.`, or `OK: the item has no pull request yet.` when there is none. A label name is split at a comma, so the label `a,hold` holds with `hold` = `hold`, as the preflight did.
- A stop of the item of the run goes into the `stopped` field of the result of the run, under the step `claim_stop:<name>`.
- The reason also gives the recovery: leave the item to the holder, or ask the holder first.

#### `branch_stop`

`branch_stop` is a function of the library: `load("@beehest//claims.star", "branch_stop")`. `branch_stop(name, pulls)` makes only the check of item 4 of `claim_stop`, with the same reason and the same step `claim_stop:<name>`. It needs no forge and no own logins.

- A workflow that pushes a branch and calls no `claim_stop` calls it before its first paid step. `examples/local`, `examples/opencode-local`, `examples/local-model-cli`, the tasks of `examples/swarm` and the workflow of `beehest init` do.
- With `pulls = True`, a stop reads the pull request of the item with `pr_read`. The reason names an open pull request on the branch, and the code is 8 under an open draft. `pulls = True` needs a forge. Without `pulls`, the code is always 13.
- A clear result makes no read of a pull request. A remote that cannot be read is no stop.

#### `hold_item`

`hold_item` is a function of the library: `load("@beehest//hold.star", "hold_item")`. `hold_item(name, id, raw, forbid_text, shown, people, key)` puts an item on hold with a note, waits for the answer, and returns a struct with the fields `note` (the text of the note), `answer` (the option that a person chose) and `by` (who chose it).

- `people` is a list of the logins that can answer (default: none). Each one answers with a comment on the issue `id`, so `id` is an issue number then, and one answer is enough. `by` holds the name. With no `people`, `beehest answer` takes the answer and records no name, so `by` is empty. Do not say who answered then.
- `raw` is the JSON text of one object with the keys `question`, `options` and `recommendation`. `options` is a list of at least two different texts.
- The call refuses a note with a blank question, a blank recommendation, fewer than two options, a blank option or an option that repeats an earlier one. It refuses text that is not a JSON object, and shows the first 200 characters. Each refusal starts with `REFUSE:` and names the field. A refused note writes no comment and no status.
- `hold_check` of the same module is the `output_check` of the step that writes the note. With it, a note that the call would refuse gets a correction in the session of the step, and the step ends the run only when no try is left. The example gives it to each step that writes the output `hold`, with two tries.
- A good note is one `item_comment` under `key` (default: `hold-note`), with the question, the numbered options and the recommendation. Then one `wait` with the options as choices and `holds` set to the id of the item. The wait sets the status `hold` once it is open and takes an answer, so a reader that sees the status `hold` sees the question and the choices too. One `item_status` with the status `open` follows the answer. The steps are `<name>-note`, `<name>-answer`, `<name>-answer-hold` and `<name>-open`. An answer that is none of the options is refused, and the run keeps waiting.
- A run writes one comment for each key. A caller that asks more than once gives each question its own `key`, or the later question gets no comment.
- `shown` is the text of the comment when it is not empty. The call checks the note as before, but the comment holds `shown` and not the note. The example passes a fixed sentence for a foreign item.
- A held run does not end. It waits for an answer, so a run in the state `done` never holds a question, and `beehest answer` takes the answer as for any wait. A held run stays open until a person answers. It gives its place in the items queue back while it waits, for at most `agents.max_waiting` items. A cancel during the wait leaves the status `hold`, and `beehest resume` reopens the run at the wait.
- `HOLD_ASKS` of the library (3) is the most times that one lane may hold an item and be answered. After that, the run refuses with `REFUSE:`.
- The example gives the plan agent the output `hold` too, and the output `acceptance_script`. A plan with a question stops the run before the implement step. After the answer, the example resumes the session of the plan (`prompts/plan_answer.md`), which writes the plan and the script again, and each later step gets the question and the answer as the key `answers` of its data file. The plan makes no commit: the implement step gets the script, saves it in the repository and commits it with the change. A plan question has the comment key `plan-hold-note-<n>`. A run that recorded its plan before the plan could ask goes on with no question and no script.
- The example gives the implement agent and each fix agent the output `hold`. An empty text means no hold. After the answer, the example resumes the session of the lane with the answer (`prompts/answer.md`) before the sweep, the push and the draft. A fix agent is resumed through `lane_answers` of `review_fix`. The loop then reads the resumed fix, not the fix that asked.
- A run that ended `done` with a hold note before this behavior stays unanswerable. Start it again with `beehest run <n>`.
- The closing line. The draft of an item with an issue number ends with one closing line, on every base: `Closes #N` when the change fixes the whole item, and `Refs #N` for a part. The draft opens with `Closes`, so the scope check holds the issue. The full review writes the output `fixes`, and only the value `full` counts: the lane that wrote the change has no say. Each end of the review with no full fix changes the line to `Refs`, also a rejected item and an item that used all of its rounds. A loop that stopped because the pull request changed writes nothing. A part merges as a pull request with `Refs`, and the merge then leaves a comment on the item and puts it on hold. A person writes what is left as a new item and closes the old one. A forge that closes an issue from a keyword only on its default branch (GitHub) closes nothing at the merge into a round branch, and the example closes the item there itself. The integration pull request copies the lines of its members, so its merge closes only the full fixes. A run that opened its draft with an older build keeps `Closes` on the trunk and `Addresses` on any other base.
- A comment that the run cannot read. A run without the sandbox, on a build host with no credentials, gets an empty text for a comment of another account, so no audit can find a claim in it. The run then asks the owner before the plan, with the choices "start the item" and "leave the item", and names the number of the comment. The second choice puts the item on hold.
- The owner of a round. The round reads its queue with `vars.round.owner` as its own login. An item that is assigned to another login is on hold, and the round names the login and `vars.round.owner`.
- The example also holds an item that a person claimed in a comment. When a comment of another account has a text, the claim audit agent (step `claim-audit`, on the `queue_audit` model and runner) reads the comments from its data file and writes the output `hold`. A non-empty `hold` names the comment. The item gets a comment with it and the hold status, and the lane ends with the reason `claimed` before the plan starts. An empty `hold` lets the lane go on. The engine matches no phrase. A run that may not hold foreign text gets an empty text for a comment of another account, and the audit does not start. This hold does not call `hold_item` and asks no question, so the lane ends and the item waits for a person to lift the hold.
- The example also holds an item that asks for a feature for one domain: one corpus, test set, customer or question. Before the plan of each item, the domain audit agent (step `domain-audit`, on the `queue_audit` model and runner, or on those of `plan` when only `plan` names a runner) reads the title and the body and writes the output `hold`. An item that only uses a domain as its example gets an empty `hold`. A non-empty `hold` gives the item a comment and the hold status, and the run waits for the owner with three choices: build it for any domain, build it as the item asks, or do not build it. The wait has no deadline, so it takes no default answer, and `beehest status` shows the question. An answer to build reaches the plan, the implementer, each fix and each review as the key `domain_ruling` of their data file. The last choice leaves the item on hold, and the lane ends with the reason `one-domain`. A new attempt of the item takes an earlier answer to build from the record (`earlier_reads`) and asks nothing, if the title and the body of the item are the same as in the run that asked. If one of them changed, or if the record has no text of the item, the run asks again. The question then says what changed, and in `beehest status` it quotes the changed lines, or says that only blank lines, the order or repeated lines changed. An earlier refusal always asks again. The merging stream asks no question about a pull request that another stream handed to it, so after a change of the text its reviews get no `domain_ruling`. When the plan, the implement lane or a fix lane holds the item, the question, the answer and the names of the people who gave it (`by`) reach each later fix and review as the key `answers` of their data file. An answer from `beehest answer` has no name, so `by` is empty and no prompt says who decided. With `vars.round.hold_people`, only the people in that list can answer a hold of the example, each with a comment on the issue of the item, and `by` holds the name.
- A comment of the owner is a part of the item in the example. The plan, the implement step, each fix and each review get the comments in their data file, in the runs of the merging stream too. The key `comments` holds the comments of the owner, oldest first, each with its `number` in the thread and its `text`. `comments_withheld` counts the comments of other accounts: their text never goes into this data, also when the run may hold foreign text. A comment that beehest wrote is left out, and so is an answer to the question about one domain, which has the key `domain_ruling`. The texts have at most 20000 characters in all. The newest comments stay, and `comments_cut` holds the numbers of the comments that are not whole. A later comment holds over an earlier one and over the body. The plan lists each point of the body and of the comments, and a full review checks each one. A point that the change leaves out is a finding, unless the owner left it out in a comment or in an answer. The run reads the comments once, before the plan. The approval comment gives the count of the owner's comments that the steps got in full, the count of the other accounts and the numbers in `comments_cut`. It also says that a later comment is not part of the change, unless it answers a question of the run. It shows only the part of the plan above the heading `## Points`, because the points can hold the words of a comment. It shows no plan, and says so, when the run cannot tell that this part holds no point: the plan has no such heading, a line that starts with `Points` and is no heading comes first, the heading stands in a code block, no text stands above it, or that text names one of the owner's comments by its number. For a foreign item it keeps its fixed sentence. The example decides on the account of a comment: GitHub gives the owner of the repository, Jira and Trello give the account of the token, and beads counts each comment as the owner's. When an organization owns the GitHub repository, no person is its owner, so each comment counts as one of another account and the steps get only the count. The `local` tracker holds only comments of beehest, so the steps get none there. A run that read one or more comments with an older build has rows with no `engine`, so its steps get no key of the comments.
- The draft of the example says what the change does. The implement step, its answer step and each fix write the outputs `pr_title` and `pr_text`. The draft opens with them and the closing line (see "The closing line" below). The check of the lane report writes a changed text with `pr_edit` (step `draft-text-<n>`), before the gate and the full review, and the reviews read the words as the key `draft` of their data file. A closing keyword in the words, or a match of a forbidden pattern, goes back to a fix as a finding, and the draft shows a neutral text until then. The finding gives the position of the pattern and never the text. If a person edits the draft on the forge during the run, the text of the person stays. After an edit that failed, the full review reads the words that stand on the forge, or no words when the forge did not give them, and the approval comment says that the edit failed. After the last round, the run writes the words of the last fix before it asks the owner, and the settle step can write new ones. The words of a draft that an earlier run opened are replaced by the words of this run, also words that a person wrote between the two runs. The draft of a foreign item keeps its fixed sentence. The merging stream does not edit a draft that another stream handed to it.

#### `hold_unmoved`

`hold_unmoved` is a function of the library: `load("@beehest//hold.star", "hold_unmoved")`. `hold_unmoved(name, id, fix, check, again)` holds an item whose fix agent made no commit. The same check of the same commit gives the same result, so a person decides. It returns a struct with the fields `stop` and `text`.

- `fix` is the result of the fix agent. `check` is the last gate, or None. The question names the commit, each failed step with its exit code, and the last 2000 characters of the report of the agent: its output `report`, or its last message.
- The comment on the item is a fixed sentence. The report of the agent stays in the question, which `beehest status` shows.
- The first answer is the text `again`, such as `run the gate again`. `stop` is then False and `text` is empty, and the caller runs the check again.
- The answer `answer the agent` opens a second question, which takes any text that is not blank. `text` then holds the answer, and the caller starts another fix with it in front of the findings.
- The answer `stop the run` gives `stop` = True. The item stays on hold, and the caller ends the run.
- `review_fix`, `examples/local`, `examples/opencode-local` and the workflow of `beehest init` call it. Each one refuses after `HOLD_ASKS` answers in one fix.
- In a dry run whose fixture has a red gate, the fake fix agent makes no commit. Give the fixture an answer for the wait `<name>-answer`.

#### `handoff_agent`

`handoff_agent` is a function of the library: `load("@beehest//handoff.star", "handoff_agent")`. It replaces `agent` for a step that can stop at its context cap. `handoff_agent(item, left, limit, name, **call)` takes the keywords of `agent` in `call` and returns the step that ended the work.

- A run that stops with the stop `context` is followed by a note step and a replacement step. The note step is named `<name>-note-<n>`. It resumes the session of the capped step, edits no file and says the note as its last message. It declares no output, so a note step that writes no file does not fail the item. It sets `timeout_as_stop`, so a note step that a timeout ends has the stop `timeout` and gets the fallback note too. The fallback note then says that the note step timed out. The prompt of the note step is `prompts/handoff.md` in the workflow folder (the example is `examples/remediation/prompts/handoff.md`), and it gets the inputs `count` and `limit`. The note step keeps only the keywords `model`, `runner`, `sandbox`, `timeout` and `idle_timeout` of the call.
- The replacement is named `<name>-<n>`. It is the same call, with the input `handoff` and no `resume`, so it starts a fresh session. The input `handoff` is empty on the first run, and the prompt of the step must accept it.
- `max_context_percent` is the cap. With no keyword the cap is 85. The call refuses a cap that is not a whole number from 1 to 85 before any agent starts, because the note step needs the rest of the window.
- If the note step stops at a cap or says no text, the note holds the stop, the commit of the capped step and its last 1500 characters. The note is cut at 2400 characters.
- `limit` is the most replacements of the step, and the library gives `HANDOFF_STEP_LIMIT` (2). `left` is one dict for the item, `{"left": HANDOFF_ITEM_LIMIT}` (3), that all calls of the item share.
- A session that the call resumes can be full before the step starts. If that first run stops at the cap, the step gets a note step and a fresh session, and the stop counts for neither limit. So such a step has up to 3 replacements, and only a fresh session that stops puts the item on hold. After the note step, no call resumes the full session again.
- The library asks `patched("handoff-resumed-<n>")` at each such stop, and `<n>` counts them in `left`. An open run that is past a stop keeps the count that it had for that step. Use one `left` in a run: a second dict counts from 1 again, and its first such stop fails the run, because a run can use the name of a patch once.
- A stop that is not `context` is returned as it is. When the last run still stops at the cap, or `left["left"]` is 0, the call holds the item with `hold_item` and sets `left["held"]` to the note. The caller ends the item. A `limit` of 0 runs the step once and holds nothing.
- An adapter that reports no context figure never reaches the cap, so for it the call runs the step once.
- The remediation example calls `handoff_agent` for the implement step, its sweep and each fix, with the cap `vars.round.handoff_percent` (default 80). The three kinds of step share one `left` for the item, so an item has 3 replacements in all, and a stop of a resumed session uses none of them. Each fix is started through the argument `fix_agent` of `review_fix`. The prompts `implement.md`, `fix.md` and `sweep.md` show the note in the input `handoff`, and show nothing when it is empty. The design, review and answer steps hand off nothing. An item that has no hand-off left goes on hold, and the answer of the owner ends the item with the REFUSE that names the cap.
- The window is the setting `agents.context_window_tokens` (default 200000). A workflow cannot read it, so the example has no key for it. For a model with a window of 1000000 tokens, set `context_window_tokens = 500000`, so that 80 percent is 400000 tokens.

#### Other orchestrators

At the start of a run, the engine lists the other orchestrators that hold items in the claim store of the project. `beehest status` shows them for an open run. A store that cannot be read ends the run, because a failed read is not "nobody else runs".

### `before_review`

`before_review` is not a builtin. It is a function of `examples/remediation/review_fix.star`: `load("//review_fix.star", "before_review")` loads it from a copy in the workflow folder. `gate` judges the code of a head. `before_review` judges the head against the base, with the result of `gate`.

`before_review(check, base, allow = None, name = "before-review")` returns `struct(ok, findings, unrepairable)`. `unrepairable` lists the findings that no new commit repairs: the closing keywords. `check` is the result of a `gate(base = ...)` call. The function reads `check.steps` (the exit code and the output of each step) from it. A step that did not pass is a finding, with the lines of its output. `base` is a git ref, such as `origin/main`, and the function reads it from the worktree of the item. It fetches nothing. To compare with a branch that is not the base of the item, call `base_fetch` first.

The function reads `facts()` first. If the project has no repository (no `source` and no `forge` in the project file), it stops the item before any step, with a message that names the keys to set. It is a refusal of the call, not a finding.

`allow` is a list of globs in the dialect of `allow_paths` of `agent`. With no `allow`, every path is allowed. An empty list, an empty entry, an absolute path, a path with a `..` part and a pattern that does not parse stop the item before any step, with a message that names the pattern.

The function runs git in the item folder with three `command` steps: `<name>-ancestor`, `<name>-paths` (only when `allow` is set) and `<name>-keywords`. The step `<name>-paths` lists the changed paths, and the builtin `paths_outside` matches them. The step `<name>-keywords` lists the commit messages, and the builtin `closing_references` reads them. A git command that fails with an exit code other than the ones that it documents stops the item with an error. It is never a finding.

A finding is a result, not an error. `ok` is true when `findings` is empty. The function gives a finding when:

- a step of the gate did not pass: the finding names the step and its exit code, and the lines of its output follow (the step of the new-tests check gives the lines `failed` and `base-pass`, or says that the head adds no new test; see the new-tests check in `gate.md`),
- the head is not a descendant of `base`, by `git merge-base --is-ancestor`. The finding asks for a merge of the base and not for a rebase, because `review_fix` stops an item whose history a step rewrote,
- the head changed a path that `allow` does not allow,
- a commit message between `base` and `head` has a closing keyword. The grammar is the one of the merge guard, so a number on the next line counts. The finding names the commit and the issue, and it is unrepairable: `review_fix` stops the item at once on it, and spends no fix round.

The steps are `command` steps, so a replay reads their records and runs no git again. A run recorded with the builtin step `before_review` does not move to this build with `resume --on-this-build`: the gate module is at version 6, and the refusal names it.

#### `paths_outside`, `closing_references`, `keep_issues` and `forbidden_patterns`

`paths_outside(allow, paths)` returns the sorted paths in `paths` that no glob of `allow` matches. It reads `allow` with the same code as `allow_paths` of `agent`, so the two judge a path alike. Unlike `allow_paths`, `allow` must be a list: `None` is refused, because a check with no scope has nothing to compare.

`closing_references(text)` returns the issues that `text` closes with a closing keyword, each as `#N` or `owner/repo#N`, in the order of the text. It reads the grammar of the merge guard.

`keep_issues(text)` returns the issues of an owner line in the form `keep #N[, owner/repo#N ...]`, each as `#N` or `owner/repo#N` with the repository in lower case. The word `keep` takes any case. Any other text gives an empty list. The merge reads the recorded owner answers with the same parser.

`forbidden_patterns(text, forbid_text)` returns the positions of the patterns in `forbid_text` that a line of `text` matches, counted from 1, and an empty list when none matches. It tests the lines as `forbid_text` of a posting step does, so a workflow can send a text back to an agent before a step refuses it. It never returns a pattern, because a pattern can be a private name.

The four builtins match text. They run no command, record no step and need no repository.

### The queue library and its reads

`queue(name, hold, label, base, own, stream)` is a function of the embedded library `queue.star`. Load it with `load("@beehest//queue.star", "queue")`. It reads the open work of the project with three builtins, and with `pr_merged` and `claim_stop` in the cases below. It returns `rows`, `free` and `pulls`. The library also exports `rank(rows, me)` and `SEVERITIES`.

#### `item_list`

`item_list(label, name)` reads the open items of the tracker and returns `items`. Each item has `id`, `severity`, `hold`, `parent`, `assignee`, `held_by`, `title`, `labels` and `foreign`. `assignee` is the assignees, joined by commas. `held_by` is the assignees that are not the account of the tracker token. GitHub compares logins without case, and Jira and Trello compare account ids. Beads names no account, so its `held_by` is the assignee. The `local` tracker keeps no assignee. `labels` is an empty list when the item has none. `foreign` is true when another account than the owner wrote the item. The `title` of a foreign item is empty unless the run may hold foreign text (see [trust](trust.md)).

- A `label` keeps the items that carry that tracker label. The tracker applies the label. An empty `label` keeps every open item.
- The read is a recorded step. A replay returns the first answer.
- A read that fails ends the step with an error. A build with no queue reader fails the call. A dry run reads an empty queue: no open item, no open pull request, and a pull request or an issue reads as open.

#### `pr_list`

`pr_list(base, name)` reads the open pull requests of the forge and returns `pulls`. Each pull request has `number`, `branch`, `base`, `author`, `draft`, `title`, `labels`, `review_decision`, `foreign` and `cross_repository`. `foreign` is true when another account than the owner wrote the pull request. The `title` of a foreign pull request is empty unless the run may hold foreign text (see [trust](trust.md)). `cross_repository` is true when the head branch is in another repository, such as a fork. A forge that does not say which repository holds the head fails the step. A run that recorded the step before the field existed goes on with rows that lack it, so a workflow file that must resume such a run reads it with `get`.

- A `base` keeps the pull requests on that base. The forge applies the base. An empty `base` keeps every open pull request.
- A project with no forge has no pull requests.
- The read is a recorded step. A read that fails ends the step with an error. A build with no queue reader fails the call.

#### `run_read`

`run_read(items, name)` reads the free slots, then the last run of each item in `items`. It returns `runs`, a list in the order of `items`, and `free`. Each run has `item`, `state`, `value`, `stop_step`, `stop_reason`, `stop_code`, `waiting` and `gave_place`. `stop_code` is the code of the stop of a `stopped` run, and 0 for any other state.

- The run that calls `run_read` is never the last run of an item that is not a round item. A run that lists its own item reads the run before it. The round item reads through the round, which ignores the caller.
- `state` is `none`, `running`, `failed`, `stopped` or `done`. `none` is an item that never ran, or whose last run was canceled.
- `value` is what the last run of a `done` item returned. It is None for any other state.
- `waiting` is True for a `running` item that waits for a person now. `gave_place` is True when it also gave its place in the `items` queue back, which at most `agents.max_waiting` items do. Both are False for any other state.
- `free` is the limit of the `items` queue, the queue of depth 1, less the runs that the library lists on it as pending or enqueued. The call reads the slots before the runs, so a run that ended a moment ago still holds its slot.
- The call reads the result of a finished run as `beehest status` does. A result that cannot be read ends the step with an error that names the run and the command `beehest run <item>`.

#### `pr_merged`

`pr_merged(base, name)` reads the pull requests merged into `base` and returns `pulls`. Each pull request has `number`, `base` and `closing`. `closing` lists the issues that the body or a commit message of the pull request closes with a closing keyword, each as `#N` for an issue of the repository of the project, or `owner/repo#N` for another repository. The keywords are the keywords of `pr_closing`. A `Refs` line or a bare `#N` closes nothing.

- The `queue` function checks the `base` field of each pull request itself: a pull request on another base delivers nothing, whatever the forge listed.
- The read gives the newest 500 merged pull requests of the base. An older delivery is not seen.
- The read is a recorded step. A read that fails ends the step with an error. A build with no queue reader, or a forge that cannot list merged pull requests, gives an empty list.

#### `queue`

`queue(name, hold, label, base, own, stream)` reads in this order: `item_list`, `pr_list`, `pr_merged` (only with a `base`), `run_read`, `claim_stop` for each stopped claim row, and `pr_state` for each owed foreign row. The steps are named `<name>-items`, `<name>-pulls`, `<name>-merged`, `<name>-runs`, `<name>-stop-<item>` and `<name>-state-<item>`. A call with a `label` makes one more `item_list` read, named `<name>-all`, so that a pull request names its item whatever the label of that item. A call with a `base` makes one more `pr_list` read with no base, named `<name>-all-pulls`, so that a hold label on a pull request of another base still holds its item. Each extra read costs one list of the tracker or the forge on each call, and only when the argument is set.

`label` keeps the rows of the items that carry that tracker label. `base` keeps the pull requests on that base in `pulls`, and names the base whose merged pull requests deliver issues. `own` is `{"logins": [...]}`, the dict that `claim_stop` takes. `stream` is the name of the stream of the reader, for a round with streams: a `done` row whose last run value names another stream is `ready`, so the stream that did not run it sees it as work to do, and a held row stays `hold`. The default, an empty `stream`, reads every run as its own. The workflow passes them. The engine reads no project setting for the choice.

Each row has `item`, `state`, `severity`, `pr`, `parent`, `author`, `changes_requested`, `labels`, the tracker labels of the item, `stop_step`, `stop_reason`, `stop_code`, `delivered`, `value`, `waiting` and `gave_place`. `waiting` and `gave_place` are the fields of `run_read`. `stop_code` is the code of the stop of a `stopped` row, 11 on a `hold` row that another person holds, else 0. `delivered` is the number of the lowest merged pull request that closes the issue of a `delivered` row, else 0. A `done` row carries in `value` what its last run returned, whoever started that run; it is None on any other row. The round of the remediation example reads it to land an approved run that the owner started with `beehest run`. A `stopped` row names the step that ended its run in `stop_step` and the start of what that step printed in `stop_reason`; `stop_reason` is also `assigned to <names>` on a `hold` row that another person holds. On any other row, both are empty. The state:

| State | When |
| --- | --- |
| `running` | The item has an open run. |
| `failed` | Its last attempt ended without success. |
| `stopped` | Its last run ended with a stop, the way `beehest status` shows it. The workflow chose the stop, so the row is not `failed`. It is not `ready` and not `done`, and the round starts no run for it. `beehest cancel` does not reach it, because the store records the stop as a finished run. The owner fixes the cause and runs `beehest run <item>`, which starts a new attempt. |
| `delivered` | A pull request merged into `base` closes the issue by a closing keyword, and the row is not `running` or `done`. It replaces `ready`, `hold`, `failed` and `stopped`. It needs a `base`. |
| `done` | Its last run succeeded, and no other row applies. |
| `hold` | The tracker holds the item, its pull request has the label that `hold` names, or another person holds the item. A held item with a succeeded run is `hold`, not `done`, so a landing that the round rejected is offered once. |
| `ready` | Otherwise. A held item is never `ready`. |

- Another person holds an item when `held_by` names a login that is not one of the `own` logins, compared without case. A name of Beads can hold a comma, so an `own` login that is the whole of `held_by` also counts. Such a row is `hold` when it would be `ready`, has no open pull request and its last run is not `done`. With an open pull request the row does not change, because a round also reviews the pull requests of other people. `beehest run <item>` does not read the queue, so it starts the item.
- If the tracker token is the token of a bot, name the owner in `own`, or the queue holds the items of the owner. On Jira the entry is the account id, on Trello it is the username, and on Beads it is the assignee name.
- A run that succeeded is offered again, with the state `ready` or `hold`, when its value holds `reason = "foreign"`, a `pr` number and a non-empty `findings` list, and `pr_state` shows that pull request as `MERGED`. The call reads the state of that number and does not look the pull request up again. A read that fails ends the step with an error.
- Each pass reads a `stopped` row again when the cause is a claim. A stop of the step `claim_stop:<name>` with the code 8, 9, 10, 11 or 13 goes to `claim_stop`, which judges the pull request of the item. A clear result gives `ready`, or `hold` when the tracker or a pull request holds the item. A stop result keeps `stopped`, with the new reason and code. The codes 10, 11 and 13 need `own` logins, and without them the row stays `stopped`.
- The stop `queue` with the code 9, which a run gets when its item is on hold at the start, clears when no hold is set in the pass.
- Without `own` logins, a stop because a branch holds other work (code 13) stays. Delete the branch on the remote and run `beehest run <item>`: the new run reads the branch again.
- Any other stop stays `stopped`: a command with `stop_on_rc`, a preflight code below 8, and a claim step with another code.
- An owed foreign review is not `delivered`: the row stays `ready` until the visit is done.
- A run whose value has a `stream` that is not the `stream` of the reader leaves the row `ready` with no `value`, and a run with no `stream` in its value is the reader's own. The key matches whatever its case.
- A reader with a `stream` reads a run that stopped at the start of an item on hold (the stop `queue` with code 9) as `hold` while the hold stands. A reader with no `stream` reads it as `stopped`.
- The rows sort by severity, then by item id as byte strings.
- `pr` is the number of the lowest open pull request whose head branch is the item id, or 0.
- A foreign record matches its keys whatever their case: `Reason`, `PR` and `Findings` read as `reason`, `pr` and `findings`.
- `pr`, `author` and `changes_requested` of a row, and the hold of a pull request, come from every open pull request, whatever its base.
- `pulls` lists every open pull request that `pr_list` returned, each with `number`, `branch`, `base`, `author`, `draft`, `title`, `foreign` and `item`. `item` is the open item that the head branch names, or empty. The `branch` of a foreign pull request is empty unless it is the id of an open item. `label` does not filter `pulls`, and an item that `label` leaves out of the rows still joins its pull request.
- The old `queue` builtin is removed. A file that calls `queue` with no load fails `beehest check workflow` with `undefined: queue` and the load line.

A run that `spawn` started reads the hold of its item in the tracker again before its first step. If the item is on hold, the run stops with the stop `queue` and the code of a held pull request, and `gather` reports it as `stopped`.

### `merge`

`merge(members, base, repo, gate, hold, own, forbid_text, name)` lands a gated union: a list of `struct(item, head, own_draft, closes, kept, closing)` in landing order, with no item twice. A call with one member merges one pull request. The batch of a round, which folds the members, gates the union once and splits a red union, is the library function `batch_merge` (see "The batch library" below). A forge with a native merge queue needs no `merge`.

A call that passes `prs`, `gate_run` or `integration` fails the check and the run. The error names the keyword and the library: `load("@beehest//batch.star", "batch_merge")`.

A member has no `approved` field. A member that holds it fails the call, and the error names the wait to use. A pull request of an `own` identity merges only on a recorded approval of its own head: the answer of a person to `wait(name = "approve-<item>", to = [...], via = <pr>, choices = ["approve <head>"])`, or an approving review of the head by the owner, a member or a collaborator in the forge. The call has no approval of its own, so the approval of one member never reaches another.

`closes` is a required list of issue numbers of each member: the issues that its pull request must close. Each number is 1 or more, and none repeats. Write `closes = []` for a member that closes nothing. A member with no `closes`, or a value that is not such a list, fails the call and the check. The merge guard refuses the member when the forge lists other issues (see Closing references in the merge design).

`kept` and `closing` are optional lists of issues as text, `#N` or `owner/repo#N`, on each member. `hold_scope` sets them. `kept` holds the issues that the owner allowed: a closing keyword in a commit message of the member may name them. The merge takes a kept issue only when a recorded answer to `wait(name = "keep-<item>")` of this run, or of an earlier run of the run item, keeps it in the form that `keep_issues` reads. A kept issue with no such answer fails the call before any gate or merge, and the error names the item and the issue. `closing` holds the closing issues that the scope check read. The merge refuses the member when the forge lists another set at the merge. A member that leaves `closing` out pins no set. A list that holds a value that is not an issue as text fails the call and the check.

`own_draft` is an optional int of each member: the number of the draft that the run opened for it. The pull request of a member stays a draft until the merge marks it ready, and the guards of the merge run before that step. The draft guard passes only when the pull request has the number `own_draft`, and the ready step then marks it ready after the guards, as it does for any draft. A member that leaves it out, or a draft with another number, is refused as before. `merge` has no `allow_ready` of its own. The value follows the same rule as `own_draft` of `preflight`: the check and the run refuse zero, a negative number and any other type, and the error names the member. `hand_off` needs no `own_draft`: its guards accept any draft, and the call marks it ready after them.

`beehest check workflow` reads each `struct(...)` member of a `members` list, and of the `prs` list of `hand_off`, with the parser that the run uses, so a wrong field is a problem before the run. The error names the member and the field, for example ``members[1]: `item` of a member of `prs` must be text that is not empty``, and is the same text that the run gives. The check reads the first wrong field of a member. A member that is a literal but not a struct, such as `1`, a dict or a list, is refused. A list, a dict or a struct that a field or a member holds counts as that type, whatever it contains. A value that only the run knows, such as a variable or a call, is left to the run: the check skips that field or that member and still reads the other fields. A file that defines its own `struct` is not read as the builtin.

It returns `merged`, `rejected`, `deferred`, `rest`, `moved`, `reason` and `tip`.

- `merged` lists the items that landed, in order.
- Each entry of `rejected` and `deferred` has `item` and `reason`. For a member that a merge guard refused, the reason is every line of that refusal, one per line. No line of it matches a pattern of `forbid_text`, with each line tested as the posting steps test it, so a step can post it with the same `forbid_text`. This holds only for patterns that do not match the words of beehest itself, such as "left out".
- `rest` lists the members after a refused member. They did not merge, and the caller gates them again.
- `moved` is true when the call merged nothing because the members on the base tip do not make the tree of the gate. `reason` then says which tree the members make and which tree the gate ran on.
- `tip` is `struct(commit, tree)` of the base tip after the call.
- `name` is required, and each call of a run needs its own.

With `gate`, the call lands the union that the gate saw, and nothing else:

- `gate` is the result of a `gate` call of this run. The engine never trusts the value that the workflow passes. It reads the record of that gate step. A made-up value, a gate of another run, a gate call after the merge, and a gate with a step that is not a pass post no status and merge nothing, and the call fails with the reason.
- The step `merge:<name>.plan` reads the base tip and folds the member heads onto it in the given order with git, without a working copy. A conflict, or a fold whose last tree is not the tree of the gate, merges nothing and posts nothing, and the call returns `moved`.
- For each member in order, the step `merge:<name>.intent#<item>` reads the tip and records the pull request as OPEN before the merge. If the tip does not have the tree of the fold before that member, the call stops: the member and the rest are deferred with the reason "the base moved while the batch ran; run the batch again". A resume after a crash counts a merge that the forge already made as done.
- Each member merges through the guards of the merge package, pinned to its head and to the tree of its prefix. Right before the merge call, the engine posts `beehest/gate` and, for a member whose head has an approval that the merge read, `beehest/review` on the head of the member.
- A member whose pull request is a draft does not merge on the checks of the draft. The merge marks it ready, waits for the checks of the ready pull request and then merges with a new intent. See [the wait](merge.md#the-checks-of-a-draft-that-the-merge-marks-ready).
- A refused member is rejected and stops the loop; the members after it come back in `rest`. A transient refusal, or a mergeable state that is still unknown after three reads (`merge:<name>.poll#<item>`), defers the member and the rest. A tree proof that stops ends the run with an error.
- The step `merge:<name>.tip` records the tip after the call.

With no `gate`, each member merges in order with no status and no tree proof, and a refusal stops the loop as above.

#### The batch library

`load("@beehest//batch.star", "batch_merge", "issue_audit")` loads the batch of a round from the library `lib/batch.star`. A project that wants another policy copies the file into its workflow folder and loads it with `load("//batch.star", "batch_merge")`.

`batch_merge(name, prs, base, repo, hold = "", own = {}, forbid_text = [], gate_run = [], integration = 0, land = True, parts = [])` lands the pull requests of `prs` with one gate run for the whole set:

- It reads the base tip with `base_tip`, which makes the worktree of the item. Every git command of the batch runs in that worktree. A member whose head is not in the repository is rejected.
- A member that `base_tip` refuses, because the pull request is not one of the owner, is rejected with the reason before any git command folds it. The other members go on. The `item` of a member must be an item id, such as `12` or `fix-login`, and a member whose item has no pull request is rejected. To gate branches before their pull requests exist, open them as drafts first.
- It folds the members in item order onto the tip with `git merge-tree` and `git commit-tree`, run by `command`. A member that conflicts with the tip alone is rejected as `conflict`. A member that conflicts only with an earlier member is held, and gated again once on the new tip; a second conflict rejects it and names the earlier member.
- It checks the union out and gates it with `gate`: the project gate, or the program of `gate_run`. The gate must report the tree of the union. A green union lands with one `merge` call. A red union splits in halves, and a single red member is rejected as `red`, or `red on top of the merged members` after an earlier part landed. The reason goes on after that first line with the `failure` of the gate (see [Splitting a red union](merge.md#splitting-a-red-union)). A union with the tree of an earlier red union is not gated again.
- A gate with no result about the code ends the call with "the gate gave no result", and blames no member. A lost gate job with a proof gates the same union again, and the second loss in one call ends the call with the host and both proofs.
- When the base moves during the batch, the rest is deferred with the reason "the base moved while the batch ran; run the batch again".
- After the last merge, `landing_proof` checks each merged member once, and `issue_audit` reads the issues.

It returns `merged`, `rejected`, `deferred`, `tip`, `tree`, `gates`, `findings`, `note`, `unproven`, `moved`, `host_loss` and `host_losses`. `gates` counts the gate runs. Each entry of `unproven` has `item` and `reason`; an item of `merged` that `unproven` names has not landed. `host_loss` lists one `gate` record for each lost gate job, and `host_losses` is the count of the host losses that the last record read. `moved` is an empty list.

`issue_audit(landed, integration = 0, name = "", parts = [])` reads the issue of each landed item with `issue_state`, and returns `findings` and `note`:

- `parts` lists the landed items that fixed only a part of their issue. The audit does not read such an issue, because it stays open. If the integration pull request closes it, that is a finding. `batch_merge` takes the same list as `parts`.
- An issue that is not closed is a finding. A read that fails is the finding "cannot read issue #N: <error>", never a pass, and the audit reads the next issue.
- The id of an item of the GitHub tracker is the number of its issue. An id that is not a plain number is a finding, and its issue is not read.
- If `integration` is not 0, it also reads the closing references of that pull request with `pr_closing`. An issue that it closes, that no landed item names and that is not closed is a finding. An earlier landing of the round closed its own issues. A read that fails is the finding "cannot read the closing references of pull request #N: <error>", and the audit goes on.
- A tracker with no issue numbers gives no findings and the note "issue states: the tracker of the project has no issue numbers, so no read ran." The first issue read tells it. If no landed id is a plain number, `facts()` tells it, and the ids are no findings. A batch that landed nothing reads no issue and gives the note "issue states: no member landed, so no read ran."
- The audit never closes or reopens an issue. A finding does not fail the call, because the batch has landed. The workflow reads `findings` and decides what to tell the owner.

#### The survival library

`load("@beehest//survival.star", "merge_survival")` loads the survival read from the library `lib/survival.star`. `merge_survival(name, base, tip)` runs git in the folder of the item with `command` and returns a struct with `merges` and `error`. `merges` has one struct for each merge commit of `base..tip`, oldest first: `merge`, `parents`, `subject`, `lost` and `deleted`.

- It reads every merge commit, not only the merge of a pull request, because a read of the pull request merges alone gives a confident zero. A commit that is no merge is not read, so a change that landed as a squash or a rebase has no entry.
- A merge that brings the base into the branch (each parent after the first is on the base) is not read. The base rewrites its own lines, and a loss of the base is no loss of the round.
- For a merge, it takes the lines that the merge added against its first parent, with `git diff -U0`.
- It compares each added line, exactly, with the file at the tip. `lost` lists a struct for each file with `file`, `count` and the first ten lost `lines`.
- The comparison is a membership test. A line that the tip holds anywhere in the file counts as kept, even when only a copy of it is left. A lost line that an equal line hides is not listed. A blank line counts as kept when the file ends with a newline.
- A file that the tip does not hold is in `deleted` and not in `lost`, because a retired file is for a person to check. A file renamed after the merge shows as `deleted`.
- A merge whose lines all survive is listed with empty `lost` and `deleted`. A range with no merge commit gives an empty list.
- A git command that fails gives the output of git as `error` and an empty `merges`. The call does not end the run. An empty `error` means that the read ran.
- `examples/remediation/workflow.star` calls it after each landing of the round itself, with the trunk as `base` and the tip of the round branch as `tip`. A hand-off round lands nothing, so it reads nothing, even after the owner merged.
- The example posts one `pr_comment` on the integration pull request for the losses that no earlier landing of the run posted, and posts nothing when there is none. The comment has one row for each merge with a new loss: the short commit id, the number of the pull request of a member of this landing or `-`, the count of new lines gone and the count of new files gone. It prints the git commands that show the files and the changes. A comment shows 40 merges at most and says how many more there are. A failed git command or a failed post is a line of the run record, and the round goes on.
- The result is a signal for a person to read. A later commit can rightly change a line, so the call never fails the run because of a lost line.

#### `hand_off`

`hand_off(prs, base, repo, own, hold, forbid_text, name)` hands the landing to the owner. The call lands nothing, runs no gate and takes no `gate_run` or `integration`. `merge` takes no `hand_off` keyword.

- `own` is required. `own`, `hold` and `forbid_text` follow the rules of the same keywords of `merge`.
- For each member, the step `batch:<name>.ready#<item>` reads the pull request and runs the guards of the merge on it, at the head of the member. A draft that passes is marked ready. A pull request that is ready already passes the same guards and stays ready. A resume replays the step and marks nothing ready again. See "The guards of a hand-off" in [merge.md](merge.md).
- A member that a guard refuses goes into `rejected`, with every line of the refusal as the reason. The pull request stays a draft, or becomes a draft again. The other members go on.
- A member with a cause that can pass goes into `deferred`, with the reason: a check that still runs, a merge state that the forge has not computed, a failed read of the forge, or a ready mark that failed with a timeout or a server error. It is a draft after the call, so a later call can take it again. A ready mark that the forge refuses for a missing permission goes into `rejected`.
- `note` holds what the owner must know before a merge: a pull request with no passed check, and each open pull request on the branch of a member. The notice to the owner has the same lines.
- The `kept` list of a member follows the rule of `merge`: a kept issue with no recorded answer of the owner fails the call.
- The call does not mark a draft ready while a review asks for changes, the pull request conflicts with its base branch, or a review thread is unresolved. The member goes into `rejected` with the reasons, and the draft stays a draft. A read of the reviews or the threads that fails fails the call.
- If a member waits, the run shows the merge state `owner_merge` and runs the `notify` command of the project once for the whole call. See `notify` in [configuration.md](configuration.md).
- Then the step `batch:<name>.watch#<item>@<round>` reads each member that still waits, and a durable sleep of one hour separates two rounds. A restart resumes the watch.
- A MERGED pull request goes into `merged`. A pull request that is not open goes into `rejected` with its reason, and nothing is drafted.
- If the head of an open pull request is not the head of the member, the call marks it a draft again, unless it is a draft already. It goes into `rejected` with a reason that names the new head, and into `moved` as `struct(item, head)` with that head. The workflow can review the new head and call `merge` again. A head that is another commit with the same tree is a rewrite and not a move.
- If a review asks for changes, or the pull request conflicts with its base branch, the call marks a ready pull request a draft again, at the first read or later. It goes into `rejected` with the reasons. An unresolved thread does not draft a ready pull request.
- If a pull request is a draft during the watch, whatever made it a draft, the member goes into `rejected` and the reason says why: the reasons to wait when a change request or a conflict stands, else "it is a draft". The call marks nothing ready again.
- The call returns when no member waits.
- A call that ends by a cancel of the run, or by an error, marks each member that has not ended a draft again, when it is open and ready for review. Each member has a limit of 30 seconds of its own. A resume of a canceled run goes on with the watch, finds the draft and ends the member as above. If a read or a draft call fails, the owner gets a notice that tells them to convert the pull request by hand, and the notice has its own limit of 30 seconds. A stop of the engine does not draft a pull request, because the run resumes.
- The call reads each pull request through the standing review of `internal/review`, so the reasons use the same words as the ready read.

#### The step field of `gate`

A `gate` result has the field `step`. The gate module is at version 7 for it, so a run that recorded a gate before it does not replay on the new build. It holds the name of the step that recorded the result, such as `gate:check#1`, the name that `beehest status` shows. A later call reads it to name the gate that a result came from.

#### The host loss fields

A `gate` result has two fields for a host job that was lost. See "The wait for a proof" in [hosts.md](hosts.md).

- `host_loss` holds `kind`, `job`, `host`, `head_or_commit`, `proof`, `note` and `at` when the gate lost its job and a proof came. It is an empty dict when the gate lost nothing.
- `host_losses` is the number of host losses in the item tree of the run, this one included. It is 0 when the gate lost nothing, and the engine then reads no other run.
- The item run records each loss as the step `<call>/host-loss`, with the loss and the count. The step counts the `/host-loss` steps of every item run of the tree from its root, so a replay reads the recorded count. If two runs of the tree record a loss at the same time, each count can leave out the other loss. The status reads the count again and holds both.
- `beehest status <run id> --json` shows `host_losses` for the tree of the run, and leaves it out at 0.
- The engine sets no limit on the count. A workflow reads `host_losses` and decides when to ask the owner.
- The review loop `review_fix.star` of the remediation example reruns a void gate with a host cause as `candidate-gate-host-<k>` at no cost to the item, and stops the loop at `HOST_LOSS_LIMIT` (5). Its result carries `host_losses` and `host_lost`. See "The host loss limit" in [durable-loop.md](durable-loop.md).


#### `own` and the approval

Nobody merges their own work, and our pull requests merge only on an approval that a person gave and that the merge read itself.

- A pull request of an `own` identity merges only when a person answered `approve <head>` to the wait `approve-<item>`, or the owner, a member or a collaborator approved the head in the forge.
- With neither, the step refuses our own pull requests.
- A pull request of any other author does not need an approval of the owner, but it gets `beehest/review` when one exists.
- A standing changes-requested review of another person blocks the merge in every case.
- The review step must not be the step that wrote the code. Nothing checks this, because the file does not say which step wrote the head.



### `spawn` and `gather`

#### `spawn`

`spawn(items, entry="main", base="", retries=0, on_open="join", again=false, name="")` starts each item as its own run of the same workflow file, and returns `runs`, a list of structs with the fields `item` and `run`.

- To gather the runs of two `spawn` calls, join their lists: `gather(first.runs + second.runs)`. A `+` with the result of `spawn` itself is refused.

- With `on_open="replace"`, `spawn` cancels the open run of an item with its children, as `beehest cancel` does, and starts the next attempt. The parent of the canceled run reads its end at once. `spawn` still refuses a failed run, an open run of another project, and an item that a run above the call executes. The default `on_open="join"` refuses an open run, as below. The cancel is part of the recorded plan of the call, so a replay cancels nothing again.

- `spawn` takes no `debounce`: the DBOS debouncer has no priority and no queue for each call, and a spawned child has both. The window is an option of `beehest run --debounce`.

- With `retries`, a whole number from 0 to 10, `gather` starts a child that failed again as the next attempt of its item, with the same input and a new login, until the retries are spent. A child that was canceled by hand is not started again.
- The retries belong to the spawn call that recorded them, not to the value that it returned. A later `gather` of the same runs waits on the last attempt of each, with the retries it has left, so the retries of a call are spent once over all its `gather` calls.

- Each child run executes the function `entry(item)` on the bytes that the parent pinned, as a child workflow of the parent on the items queue of its depth. The queue has `agents.max_concurrent` places.
- A run that `spawn` started may call `spawn`. A run that a user started is at depth 0, and each child is one level deeper than its parent. The project key `max_spawn_depth` caps the depth, 3 by default.
- Each depth has its own queue: `roots` for the runs that `beehest run` starts, `items` for depth 1, then `items.2`, `items.3` and so on. A parent that waits in `gather` holds a slot of its own level only, so its children always find slots.
- An item that waits for a person gives its place back, for at most `agents.max_waiting` items of each queue. So a queue holds at most `max_concurrent` plus `max_waiting` open runs. See [the places of the items queues](durable-loop.md#the-places-of-the-items-queues).
- The limits of the queues add up: with `max_spawn_depth` 3, at most 4 times the limit of one queue are open at once. The agent queues still cap the agent steps.
- At start, the engine registers one queue for each depth up to the highest `max_spawn_depth` of the projects. If a run that can run again (open, canceled or failed) sits deeper, the engine also registers the queues down to the children of that run, which its replay starts again. A project file that lowers the cap does not strand a run on a queue that no worker reads.
- The tree cost cap `agents.max_tree_budget_usd` sums every level of the tree. `beehest cancel` of the root cancels every level. A cancel of a run in the middle cancels the runs below it, and its parent sees a child that did not finish.
- A child of a round item is cut at the base of the round item, `round/<base>`. A workflow that has a round base setting passes it as `base`, and `spawn` checks that it equals the base of the round item.
- A child run that finished with success is reused and does not run again, unless the call has `again=true`: then the item starts its next attempt. A round passes `again=true` for the rows that its queue read as ready, because such a row can have a run that succeeded: a run of another stream, a foreign review that is owed another visit, or a stop that no longer stands.
- A cancelled run, or no run, starts the next attempt.

`spawn` refuses:

- An item that has an open run, unless the call has `on_open="replace"`. A resumed run plans its later `spawn` calls again, and it goes on with an open run that it spawned itself.
- An item whose last attempt failed.
- The parent itself.
- An item that is in `items` twice.
- A child that would run deeper than `max_spawn_depth`. The error names the item, the depth and the cap: `item 24 would run at depth 4, and the project has a cap of 3`.
- A `base` that differs from the base of the round item that calls `spawn`. The error names both bases. An item that is no round item has no base to compare, so `spawn` cuts each child at the `base` of the call. The gate of the child reads the pin file at the same branch.

#### The start limit of a project

With `lane_start_gap_minutes` in the project file, two lanes of the project start at least that far apart. A lane is a run that the `spawn` of a round item starts. A run that any other workflow spawns, and a run that you start with `beehest run`, has no limit.

A new lane takes one start before its first step. The starts of a project are on one queue of the store, so two rounds or two streams of the project share the limit, and a restart of the engine keeps it.

A new attempt of an item takes a new start, a retry and a review of a foreign pull request included. A `beehest resume` of a lane that already started takes none.

The gap that applies is the one the project file holds now. After you change it and start beehest again, a lane that waits takes the new gap, and it starts at once when you take the key out.

A waiting lane is an open run. It holds a slot of the items queue and its login, and it counts for the lane cap. The wait counts toward the `timeout` of a `gather`, so give the timeout room for the starts of all its lanes.

`beehest status` shows `waits for the start limit of 30m0s, can start at <time>` on the line of the run. The JSON form has `start_wait`, with `gap` and `can_start_at`. `beehest cancel` cancels the queued start with the run, so a canceled lane uses no start.

#### `first_of`

`first_of(runs=None, topics=None, timeout="", name="")` waits for the first of three events and returns `struct(kind, run, outcome, runs, message)`. The call needs at least one of `runs`, `topics` and `timeout`.

- `kind` is `"run"` when a run of `runs` ended, `"message"` when a message came on one of `topics`, and `"timer"` when `timeout` passed first.
- For `"run"`, `runs` lists every run of the call that ended in the read that found the first one, in the order of the call, each as `struct(item, run, outcome)`. `run` and `outcome` are the first of them: `run` is the run as `spawn` returned it and `outcome` has the fields of a result of `gather`. For `"message"`, `message` is the value of the message. For `"message"` and `"timer"`, `run` and `outcome` are `None` and `runs` is empty.
- A run that an earlier `first_of` call of this run returned, as `run` or in `runs`, does not win again, so a loop passes the same list on every turn. A call with no topics and no timeout, and no run left, is refused.
- A run that failed with retries left starts again as in `gather`, and does not end the wait.
- The topics are user topics. The topic `beehest.child` is reserved: a run of a child sends it to its parent when it ends, and `recv` skips it. The topic `beehest.answer` is reserved: `beehest answer` sends it, and only `wait` reads it.
- Each turn reads the rows of the runs in the recorded step `first_of:<name>#<n>.look<turn>`, then waits on the inbox. The end notice wakes the parent at once. If the notice does not come, a turn ends after 60 seconds and reads the rows again, so a lost notice costs one minute and never a hang.
- A timeout is the recorded step `first_of:<name>#<n>.deadline`, as in `gather`. A restart keeps the first deadline.
- A message on another topic stays on the inbox of the run until a `recv` or a `first_of` call names its topic.

#### `gather`

`gather(runs, fail="return", timeout="", on_timeout="", name="")` waits for every run and returns `results`, a list in the order of the call. To wait for the first run that ends, use `first_of`. `gather` has no `until` keyword.
- If `fail="raise"` and a run failed, the call waits for every run.
- A run that this run did not spawn is refused with `run <id> is not a child of this run`. `gather` accepts only the runs that a `spawn` call of this run returned, including a run that `spawn` reused because it had finished. The check reads no store: the plan of each `spawn` is a recorded step, so a replay or a fork of this run lists the same runs. The dry run and `beehest check workflow` cannot see this, because the runs exist only at run time.
- Each result has the fields `item`, `ok`, `error`, `merge`, `sent_back`, `closed`, `stopped`, `cost_usd`, `cost_estimated`, `cost_unknown`, `value`, `attempts` and `open`. `attempts` counts the runs of the item that this call waited for.
- `cost_usd` is the spend of the child run and of every run below it, in dollars, as the run cap counts it. It holds each attempt of the run that `gather` or `first_of` started again, and an agent that a cancel stopped. The step reads it once, when the wait ends, and records it with the outcome, so a replay returns the same number.
- `cost_estimated` is True when a part of that spend is an estimate. `cost_unknown` is True when a part of that spend has no price, or when a step with no cost cap ended early with no dollars that beehest knows, so the real spend can be higher than `cost_usd`. An agent that still runs when the wait ends has no cost yet, so `cost_unknown` is True. With no cost cap for the call, a Codex, Gemini or OpenCode agent, or an agent that named no session, that a timeout, an idle timeout or a cancel stopped before it reported a cost or a token count adds 0, and `cost_unknown` does not show it ([the cost of an agent call](durable-loop.md#the-cost-of-an-agent-call)). A record that an older build made has neither mark, and both read False.
- A run of `spawn` with retries left that failed does not end the wait and does not trigger `fail="raise"`. The call records the plan of the next attempts as one step, starts them, and waits again. A replay starts nothing twice.
- `beehest resume` of a parent reopens only the last attempt of each item. An earlier attempt that a retry replaced stays failed, and the parent goes back to the start of the last attempt.
- The wait is one recorded step that reads the rows of all the runs, so the record does not depend on the order in which the children end.
- With `fail="raise"`, the step cancels the runs that are still open when it sees a run that failed, and records all the outcomes. The call then fails with the error of that run.
- A restart replays `spawn` and `gather` from the records, and each child keeps its own output.

#### `publish` and `progress`

`publish(key, value, name="")` sets the value of a key of this run and returns None. A second call with the same key replaces the value. `progress(runs, key, name="")` reads the value of that key from each run and returns a list in the order of the call. Each element has the fields `item`, `run`, `set` and `value`.

- A key has 1 to 64 characters from `a-z`, `0-9`, `_`, `.` and `-`, and starts with a letter or a digit. A key that starts with `beehest.` is reserved. The check of a workflow file refuses a literal key that breaks the rule, and the run refuses a computed one.
- A value is a dict with string keys, a list, a tuple, a string, a number, a bool or None, at most 64 KiB as JSON, as the value of a child run is. The engine hides secrets in the value before it stores it.
- `publish` sets a DBOS event of the run, named `u.<key>`, and the event `beehest.keys`, which lists the keys of the run in the order of their first use. DBOS has no call that lists the events of a run.
- `progress` does not wait. A run that published nothing under the key reads `set = False` and `value = None`. A published None reads `set = True` and `value = None`.
- `progress` accepts only the runs that a `spawn` call of this run returned, as `gather` does, and refuses any other run with `run <id> is not a child of this run`.
- For a child that `gather` started again, `progress` reads the latest attempt, and `run` is the id of that attempt.
- `progress` reads all the runs in one recorded step, so a replay of the parent returns the values of the first read, even if a child published again since.
- `beehest status <run id> --events` prints the keys of a run and their last values, one line each, while the run goes on and after it ended. Add `--json` for one JSON list.

#### The deadline of a group

`timeout` is a duration above zero, such as `"10m"`. It sets a deadline on the wait. At the deadline, each run that is still open gets `ok = False` and `error = "deadline"`, and `on_timeout` says what happens to it:

- `"cancel"` (the default when `timeout` is set) cancels the run and its children, as `beehest cancel` does. Its `open` is False.
- `"return"` leaves the run running. Its `open` is True, and the workflow can wait for it again or cancel it.

A run that ended before the deadline keeps its own outcome. `on_timeout` with no `timeout` is refused, and so is any other value of `on_timeout`.

The deadline is a recorded step, `gather:<name>#<n>.deadline`, before the step of the wait. A parent that restarts during the wait reads the first deadline and does not start a new one. With `"cancel"`, the step of the wait records the outcomes and cancels nothing, and the step `gather:<name>#<n>.cancel` after it cancels the runs that were open. So a crash between a cancel and a record cannot change a `"deadline"` outcome. A deadline is not a failure: `fail="raise"` does not raise for it.

#### `cancel`

`cancel(run, name="")` cancels one run that a `spawn` call of this run returned, with its children, and returns `cancelled`.

- `cancelled` is True when the call ended a run that was open. It is False when the run had already ended, with success or not. The store leaves an ended run as it is.
- A run that `spawn` reused because it had finished is ended, so `cancel` returns False for it and stops nothing.
- For a child that `gather` started again, `cancel` ends the latest attempt and its children, and `cancelled` is True only when that attempt was open. A deadline cancels the latest attempts too.
- A run that this run did not spawn is refused with `run <id> is not a child of this run`.
- The call is two recorded steps. `cancel:<name>#<n>.open` records whether the run is open. `cancel:<name>#<n>` then cancels it, setting the cancel mark first as `beehest cancel` does, so an engine that stops gives the claim of the run back at its next start. The read is recorded before any cancel, so a cancel step that runs again after a crash still returns True for a run that it ended.
- `beehest resume` of the parent does not reopen a run that `cancel` or a deadline canceled.

#### `stream`

`stream(run, after="", timeout, name="")` returns the redacted entries of the agent stream of a run that a `spawn` call of this run returned, and the next cursor. It returns `entries`, `next` and `ended`.

- Each entry has `seq`, `attempt`, `kind` and `text`. The kind is `text` or `call`. The entries are the texts and calls of the agent that `beehest status --follow` prints, redacted when the agent wrote them. A [message of a person](durable-loop.md#talk-to-a-running-agent) is not among them.
- `after` is empty, or the `next` of an earlier call. The call returns the entries that follow it. `next` is the cursor of the last entry returned, and it is `after` when the call returns no entry. A text that is not a cursor that `stream` returned is refused.
- `timeout` is required and above zero. The call returns at once when an entry exists. Otherwise it waits up to `timeout`, and returns no entry, `next = after` and `ended = False`.
- One call returns at most 200 entries and 64 KiB of text, and always at least one entry when one exists. The caller loops until `ended`.
- `ended` is True when the run had ended before the read and no entry is left after `next`. A call on an ended run does not wait, whatever `timeout` says. A cancelled or failed run ends the same way.
- A run that this run did not spawn is refused with `run <id> is not a child of this run`. A child of a child is refused too. For a child that `gather` started again, the call reads the latest attempt, and a cursor of an earlier attempt starts that attempt at its first entry.
- The call is two recorded steps. `stream:<name>#<n>.deadline` records the time at which the wait ends. `stream:<name>#<n>` records the entries, the cursor and `ended`. A replay returns the record and reads nothing.

#### The value of a child run

`value` is what the entry function of the child returned with a plain `return`. It is None when the child returned nothing or did not succeed.

- The entry function of a run that `spawn` started may return a dict with string keys, a list, a tuple, a string, a number, a bool or None. The value is nested at most 32 levels deep and is at most 64 KiB as JSON.
- A tuple reads back as a list. A number reads back as JSON text reads: a float with no fraction, such as `2.0`, reads back as the int `2`.
- Any other value (a struct, a function, a dict with a key that is not a string, a float that is not finite), or a larger value, fails the child. The error names the problem and tells the author to return a value that is safe or to remove the return.
- The engine counts the bytes while it converts the value, and stops at the limit. A value that shares one list many times is therefore refused before it is built.
- `beehest status --json` does not show the value, because a value can be 64 KiB. Read it with `gather`.
- The value is part of the recorded result of the child run, so a parent that restarts reads the same value. The child writes nothing outside the worktree to report what it found.
- A run that a user started keeps the value that its `main` returns, so the `queue` row of a done item shows it (`value`). A value that the run cannot keep is dropped, and it never fails the run.

Before this rule, the engine dropped what a spawn entry returned. A spawn entry that still ends with `return command(...)` or `return struct(...)` now fails its child. Check each entry that `spawn` names: return a safe value or None, or remove the return.

#### Retry after a failed `gather`

The retry route for a parent that failed in a `gather` is `beehest resume <parent>`. The resume:

1. Finds the step that started the failed child.
2. Notes on the parent which children the raise canceled.
3. Rewinds the parent to that step.

A child that failed after the parent stopped its wait for it (`on_timeout="return"`) moves the parent back to no step, if the parent finished other work after that wait and no later `gather` or `first_of` took the end of the child. The parent opens that child again where it replays the `spawn`.

`spawn` and `gather` then run again. The parent takes a fresh claim for the failed child, and opens the child again on the items queue of its depth. A child at depth 2 or 3 opens its own failed children in the same way.

The parent also opens each sibling again that the raise canceled while it was open, so that no child stays canceled and fails the next `gather`. The children that finished are reused, and the new `gather` reads the new outcome of each opened child.

- The `gather` step records the ids of the runs that its raise canceled, and the resume reads that record before it rewinds the parent.
- A child that a user canceled by hand is not in the record. The resume leaves it canceled, and the next `gather` reports it as a failed outcome.
- An engine can stop while the parent opens a child. The next engine replays the parent, and the child runs once.
- The raise cancels the children of each canceled child, so no phase of a canceled child stays in the queue.
- A canceled child gives its claim back on the next tick of the engine, not when the `gather` returns. If a resume comes right after the raise, the parent waits for that claim before it opens the child.
- A resume of a parent that was canceled opens no item run again. The parent reads the end that the child has.
- A failed parent cannot be cancelled, and a new attempt of it is refused until it resumes.

### `send` and `recv`

Each run has one inbox. A run sends a message to its parent or to a child, and a run reads its own inbox by topic.

#### `send`

`send(to, topic, value, name="")` puts a message on the inbox of another run, and returns `id`, the id of the message.

- `to` is `"parent"`, `"item:<id>"`, or a run that a `spawn` call of this run returned. `"parent"` names the run that spawned this run. `"item:<id>"` names the open run of an item of the project of this run, which can be the item of this run.
- `topic` is lowercase letters, digits, `.`, `_` and `-`. A topic that starts with `beehest.` is reserved.
- `value` is a value that encodes as JSON: text, numbers, booleans, lists and dicts. The encoded value is at most 64 KiB, and secrets are removed from it.
- The id is the id of the sending run, a colon and the step name, such as `item-21-r1:send:tell#1`. The send is a recorded step, so a resumed run inserts the message once.

`send` refuses `"parent"` in a run that a user started, any other text, and a run that is not a child of this run. `beehest check workflow` refuses a literal text that is not `"parent"` or `"item:"` and an item id. A text that the file builds at run time gets the same check from the run, and a bad id gets the error of `beehest send`.

A send to `"item:<id>"` finds the open run in the same way as `beehest send`: the id must be an item id, the item must have a run, and the run must be open and made by a build of this version. The refusals have the texts of `beehest send`, such as `item <id> has no open run`. An item may send to its own open run. The run must be of the project of the sender, as `beehest send` has no project check. Otherwise the send is refused with a text that names both projects.

The lookup is a recorded step, `send:<name>#<n>.to`, or `send#<n>.to` for a call with no name. It holds the id of the run and runs before the send step. A replay reads the record and looks nothing up, so the message goes to the run that the first try chose. If that run ended after the lookup, the message waits in an inbox that nobody reads, as with `beehest send`. In `beehest check workflow --dry-run` no other item has a run, so the dry run ends at this step with the note `send a message to an item`.

A send to a child goes to its latest attempt: the run that `gather` started again last, or the run that `spawn` returned. If that attempt ended, the send is refused with `item <id> has no open run`, as no attempt reads the message. The check is part of the recorded send step, so a replay gives the same answer.

#### `recv`

`recv(topic, timeout, name="")` waits for the next message of the topic on the inbox of the run. It returns `value`, `sender`, `id` and `timed_out`.

- `timeout` is required, such as `"10m"`. When it passes, `timed_out` is true and `value` is None.
- The messages of one topic come in the order that they were sent. A message of another topic waits for a later `recv` of its topic.
- The deadline is a recorded step, `recv:<name>#<n>.deadline`, or `recv#<n>.deadline` for a call with no name, so a resumed run waits only the time that is left. The step holds the end time and the topic.
- While `recv` waits, `beehest status` shows the call as the step that runs now, and the note `waits for a message on topic <topic> until <time>` with the time left. `status --json` has the field `receiving` with the topic, and `deadline`. A `recv` that takes a message that is already on the inbox shows nothing. The same rule names the call of a `first_of` or a `gather` with a timeout (`first_of:<name>#<n>`, `gather:<name>#<n>`) as the step that runs now, in place of the record of its deadline. These two calls show no topic.
- While `stream` waits for a new entry, `beehest status` shows the call as the step that runs now (`stream:<name>#<n>`), and the note `waits for the agent output of run <run> until <time>` with the time left. `status --json` has the field `streaming` with the id of the child run, and `deadline`. A `stream` that finds an entry at once shows nothing.

#### `beehest send`

`beehest send <item> --topic <topic> <text>` puts a message on the inbox of the open run of the item. `--json <file>` gives the value as a file of JSON in place of the text. The command prints the id of the message. A second send with the same `--key` to the same run inserts nothing, so a repeated send delivers once. The sender of the message is `cli:<user>`. To talk to the agent and not to the workflow, use [`beehest say`](durable-loop.md#talk-to-a-running-agent).

### `command`

A `command` step has six settings besides `run`, `timeout`, `host` and `name`: `max_new_processes`, `slots`, `stdin`, `env`, `stop_on_rc` and `sandbox`.

The `env` setting of `command` and `write` refuses the name `SSH_AUTH_SOCK` as a key. The check refuses a literal key. The call refuses every other form: a key that the workflow builds, a dict held in a variable and a `**` spread. This refusal is separate from the `env` builtin, which refuses to read the variable.

A `command` can run twice after a crash that cuts the step before its record. Put a program that changes a system outside the run in `write`. A `command` with `host` and a slot class records its host job as its own step, so the resume waits for the same job. When the build host is this machine, the next start kills the program of the first run, and the step runs again.

#### `host` and `at`

A `command` with `host` and no `at` starts in the work root of the build host. It gets no files of the repository.

With `at = tested.head`, where `tested` is the result of a `gate` of the same run, the build host makes a new clone at that commit and the program starts in the clone.

- `at` takes the `head` of a `gate` or of a `pr_fetch` that the same run recorded. The engine refuses any other commit.
- The clone has the branches of the remote, so `origin/<base>` names the base of the round.
- The program gets the rights of a gate on that host. The engine passes it no token, no login, no ssh key and no variable of its own. What the user of the host has in its own session, such as an ssh agent, the program has too.
- The clone is deleted when the program ends. Work that must stay needs a push.
- The record of the step holds the commit in `at`.
- `beehest check workflow --dry-run` refuses a program on another machine that needs a file of the repository and has no `at`. It reads three forms: a program with a relative path, a word that starts with `./` or `../`, and the script of a shell, such as `["sh", "scripts/m.sh"]`. An absolute path passes. `failure = "return"` does not cover this refusal. The dry run sees only the calls that its walk reaches.

#### `slots`

`slots` is the name of a slot class, such as `slots = "mutation"`. It limits the host jobs of one kind.

- A step with `slots` needs `host`. A step with no `host` is refused.
- The `host` block of the project lists the class and its count in `slots`. The engine runs at most that many jobs of the class on one host at once. A job that finds no free slot waits in a durable queue and starts when a job of its class ends.
- A class that the `host` block does not list, or lists with the count 0, is refused when the step runs. The refusal names the class and the host.
- A job of another class never waits for the class.
- A step with `host` and no `slots` runs in the class `default`. The `host` block sets its count in `slots = {"default": 2}`, and it is 1 when the block names none. A step with `retries` takes no slot.
- `beehest check workflow` refuses a literal `slots` that is blank, and a literal `slots` with no `host`.

#### `max_new_processes`

`max_new_processes` is a whole number from 1 to 100000. It caps the tasks of the program and of everything it starts at `max_new_processes` besides the program itself. A thread counts as a task, so a program with many threads reaches a small cap early.

- A step with no `max_new_processes` has no cap. A step with `host` cannot set it.
- An agent run and a gate command in the sandbox take no cap. On Linux, with `agents.reap_leftovers` true, an agent run, a gate command in the sandbox and a command step in the sandbox also run in a scope that has no cap. The scope stops when the run or the command ends. On a host where no scope starts, they keep the process group kill only. If the scope of one command in the sandbox does not start after scopes started for the run, the step reports that the sandbox did not start the command, and names the fix.
- A command step with no cap, on Linux, with `agents.reap_leftovers` true, also runs in a scope that has no cap. The scope stops when the step ends, so no process of the step outlives it. With the setting false, the step keeps the process group kill only. On a host where no scope starts (no systemd user bus), the step also keeps the process group kill, and the log holds one warning for agent steps, command steps and gates. A step with `max_new_processes` fails there. A gate with the sandbox off runs in the same kind of scope as such a command step. A command step that runs on another host takes no scope on this machine.
- A program that starts a process past the cap fails. When it fails and its output shows a failed start (the text "Resource temporarily unavailable", "Cannot fork" or "fork: retry:"), the output ends with a line that names `max_new_processes`.
- `beehest check workflow` refuses a literal value that is not a whole number in range.

| | Linux | macOS |
| --- | --- | --- |
| Mechanism | The program runs in a transient systemd user scope with `TasksMax` set to the cap plus one. | The per-user limit: the process count of the user at the start plus `max_new_processes`. A helper that the engine starts from its own binary sets it with the `setrlimit` system call. |
| What counts | The kernel counts the tasks of that control group alone. Other programs of the user do not use the cap, and the cap is exact. | There is no counter for one tree. The cap is shared with the other programs of the user. A user with root rights has no cap. |
| Cancel, timeout or the end of the step | Stops the scope, which kills every process in it, also a child that called `setsid`. | Kills the process group, each group that a child of a member leads, and the groups below these. A child that called `setsid`, or one in a group that a shell made with `set -m`, survives the normal end of the step. It also survives a cancel or a timeout if the leader of its group is then not a child of a process in one of these groups. |
| Failure to set the cap | The step fails with "max_new_processes needs a systemd user manager", and the program does not start. | The step fails with "could not set max_new_processes" or "could not count the user's processes", and the cause. |

On Linux, the scope needs a systemd user manager with the pids controller. The error says which cause it saw:

- If `XDG_RUNTIME_DIR` is not set (cron, a system service with `User=`, `sudo -u`), it says to set `XDG_RUNTIME_DIR=/run/user/<uid>`.
- If it is set, it says the user manager is not running, and names `loginctl enable-linger`.

There is no fallback to the per-user limit on Linux, because it would look the same and count the wrong thing.

On macOS, the helper reports a failure on a pipe that the program never holds. A program that exits with code 125, or prints similar text, therefore keeps its own result.

#### `stdin`, `env` and `stop_on_rc`

| Setting | Meaning |
| --- | --- |
| `stdin` | A string that the program reads. |
| `env` | A dict of strings that the program gets as variables. It cannot set a name that starts with `DBOS__` or `BEEHEST_`. |
| `stop_on_rc` | A list of exit codes from 1 to 255. |

- A step with `host` takes neither `stdin` nor `env`, because a host job takes a command line only.
- The engine evaluates `stdin`, `env` and `stop_on_rc` before the durable step, and the record keeps the stop. A replay builds the same request, and a stopped step stays stopped.

When the exit code of the program is in `stop_on_rc`, the item ends with the name, the code and the output of the step, and no later step runs.

- `beehest run` prints them and exits with code 1.
- `beehest status` shows the state `stopped` and `stopped at <step> rc <n>: <output>`. `<step>` is the record name, such as `command:probe#1`. `<output>` is the output of the step on one line, cut at 120 characters. A step with no output has no `: <output>`.
- Other codes stay readable as `rc` and `stdout` of the returned struct. A workflow can send code 1 to a fix round and stop on code 2.

#### The size of the output

beehest holds at most 16 MiB of each output stream of a program that runs on this machine.

- A `command` step whose program prints more on `stdout` fails with an error that says so, because a workflow must not read a cut value. Write the output to a file, and print only what the workflow reads. With a `sandbox`, the two streams are one output and share the limit. No retry follows this error.
- A `stderr` that is longer keeps its end from the first whole line, after a line that says that the start is dropped. A last line that is longer than the limit is dropped whole.
- A `gate(run = ...)` step keeps its exit code, which is its verdict, and the end of a long output after that line. The end can start in the middle of a line. Such a step with 16 MiB of short lines adds about 128 MB to the state store and, in a measured run, held 507 MB of memory at its peak, or 915 MB with four such steps at the same time.
- A step of the project gate keeps its exit code and the last 16 KiB of its output.
- A git call of the engine holds at most 64 MiB, and fails with more.

#### `stderr`

The returned struct also holds `stderr`, the second output stream of the program, apart from `stdout`.

- A step with `host` has an empty `stderr`, and so has a dry run. The one exception is a host job whose log cannot be read: its `stderr` is one line that says so.
- A host job that failed gives the end of its log as `stdout` (the last 16 KiB). A job that succeeded gives its log in the same way, so a workflow reads what the program printed. A log that cannot be read leaves `stdout` empty and says so on `stderr`, and `rc` still says how the job ended. The tail can start in the middle of a line. A log of 16 KiB or more gives the line `The start of this output is cut.` and then the tail without its first word, so the output holds no part of a word.
- The engine records `stderr` in the run database like `stdout`, so a program must not print a secret to either stream.
- A run recorded before the field existed has no `stderr`. A workflow that reads it fails on a replay of that run.

#### `retries`, `backoff` and `failure`

| Setting | Meaning |
| --- | --- |
| `retries` | A whole number from 0 to 10. The default is 0. |
| `backoff` | The wait before the first retry, a duration above zero such as `"2s"`. The wait doubles before each later retry, and stops at 10 minutes. A `backoff` above 10 minutes is refused. It needs `retries` of 1 or more. With no `backoff`, the first wait is 100 ms and no wait is longer than 5 s. |
| `failure` | `"raise"` (the default) or `"return"`. |

- A try that exits with a code that is not zero, and not in `stop_on_rc`, starts again until the retries are spent. A code in `stop_on_rc` is never retried.
- An error of the step also starts again. A cancel is never retried, and neither is an error that no retry can cure, such as a lost host or an output longer than beehest holds.
- A program that is not found is no error of the step. The try ends with a code that is not zero (127 with no sandbox), so the first rule applies to it.
- The result has the field `attempts`, the number of tries. After the last try, `rc` is the code of that try.
- Each try of a call with `retries` is a recorded step `<call>/try<n>`, and the wait before the next try is a durable sleep. The step of the call records the result after the last try. A replay reads the records and runs no try again. A crash during try n resumes at try n, after the rest of its wait, and never runs an earlier try. A call with no `retries` is one step.
- After the last try fails with an error, the error of that try is the error of the call.
- With `failure = "return"`, an error of the step that is left after the retries becomes the field `error` of the result, with `rc` -1 and empty `stdout` and `stderr`, and the run goes on. The default ends the run with the error. A cancel of the run always ends it.
- A step with `slots` takes no `retries`, because it runs as a queued host job.
- `agent` takes no `retries`.
- `beehest check workflow` refuses a literal `retries` out of range, a `backoff` that is not above zero or is above 10 minutes, a `backoff` with no `retries`, `retries` with `slots`, and a `failure` that is not `"raise"` or `"return"`.

#### `sandbox`

`sandbox` runs the program of a `command` step under the sandbox enforcer that the gate uses (Seatbelt on macOS, Landlock on Linux). Use it for a program that runs code an agent wrote, such as `make` or a test run.

- The value is `sandbox(network = [...])` or `None`. A step that leaves the keyword out, or gives `None`, runs with no sandbox. The `sandbox` key of the project does not apply to a `command` step.
- The plan is the plan of the program gate (see [the program gate](sandbox.md#the-program-gate)). The program reads the system folders, the work folder, the shared git folders and the `sandbox_read` paths. It writes a disposable copy of the work folder, its own temporary folder and the `gate_allow_write` paths. It cannot read the home folder of the owner, so it cannot read the `gh` login, the keychain or `~/.ssh`.
- The `network` list replaces `gate_network` of the project for this step. The default is no network.
- Git reads the `user.name` and `user.email` of the engine, and no config file of the owner (see [Git in the sandbox](sandbox.md#git-in-the-sandbox)). Go and `bd` start and answer: `go env GOCACHE`, `git config user.name` and `bd --version` print their values. `go env GOCACHE` computes the default path from `HOME` and reads no file in the cache. A program that compiles needs the Go folders (the build cache, the module cache and `GOPATH`): the project lists them in `sandbox_read` and `gate_allow_write`, the same two keys that give them to the gate.
- The step cannot use `sandbox` together with `host`, `stdin` or `max_new_processes`. A sandboxed program gets no input and no process cap.
- The step is refused, and the program does not run, when the folder of the item is not a clone or a worktree of beehest, or when no enforcer can run here. The output then starts with "beehest sandbox:" and the code is 1.
- `beehest check workflow` refuses a literal `sandbox` that is not `sandbox(...)` or `None`, and a literal pair with `host`, `stdin` or `max_new_processes`. It prints a note for `sandbox = None`.

#### The environment of the program

The program of a `command` step gets a small environment: the names that an agent run also takes from the caller (the path, home, locale, proxy and certificate variables, and no `SSH_AUTH_SOCK`), then the variables of `env`. beehest passes it no other variable. A step with no `sandbox` runs as the owner, so it can still read the environment of the other processes of the owner. The `env` builtin refuses the name of a secret, so a workflow cannot read a token from the environment of the engine.

Every `gate` step in the sandbox of the project gets the same names as a `command` step, and the variables that `gate_env` of the project names. It gets no other variable of the engine. The first line of its output names each variable (see [The variables of the gate](sandbox.md#the-variables-of-the-gate)).

With no sandbox, a program `gate` with a `host` that is this machine, and a program `gate` with `at`, get the same names as a `command` step. Any other `gate` step with no sandbox keeps the environment of the process.

A gate that runs in the sandbox of the project gets no `SSH_AUTH_SOCK`, and the sandbox refuses a `sandbox_read` or `gate_allow_write` path that holds the socket of the engine. A gate that runs with no sandbox keeps the variable, because it runs as the owner and the socket is a file that it can find. That is a limit. A gate on a build host reaches the host over the ssh of the engine, which the step does not see.

### `write`

`write(run, read_back, undo, stdin, env, timeout, name)` is a `command` step for a program that changes a system outside the run.

- It takes `run`, `stdin`, `env` and `timeout` with the rules of `command`. It takes no `host`, `stop_on_rc`, `max_new_processes` or `sandbox`.
- The result has the fields `stdout`, `stderr`, `rc`, `attempts`, `key` and `skipped`.
- It takes `retries` and `backoff` with the rules of `command`, and no `failure`. Each try runs the read-back first, so a try after a write that landed is skipped. All the tries have the same key.
- A write runs on this machine only.
- The program of `run`, `read_back` and `undo` is pinned like the program of a `command`. A script that changes between the first run and a resume is refused. A `read_back` or `undo` list that is not a literal is counted as a dynamic command.

#### The key

The engine puts a key in the variable `BEEHEST_WRITE_KEY` of the program, the read-back and the undo. The key is the SHA-256 hash of the run id and the step name, cut to 32 hexadecimal characters. A replay has the same run id and the same step name, so it has the same key, and the outside system can drop a repeat. If the engine stops after the write and before the step is recorded, the replay runs the step again with the same key.

A rerun is safe when the call has a `read_back`: the read-back finds the finished write. A rerun with no `read_back` is not safe today. The program runs again with the same key, and neither beehest nor the forge can tell if the outside system dropped the repeat. A later change asks the owner before the program runs again.

#### `read_back`

`read_back` is an optional program. It runs first in the same step, on a first run and on a replay.

- If it exits with zero, the write is done. The step does not run `run`, and records the output of the read-back with `skipped` true.
- Any other code means not done, and `run` starts.
- The read-back must be a pure check that changes nothing, because it also runs on a first run.
- A read-back that cannot start fails the step.

#### `undo`

`undo` is an optional program. A write with an `undo` joins the undo list of the run, unless the read-back skipped it.

- The engine cannot tell a write that another party made from its own write that a crash cut off before the record, so the replay of such a write registers no undo either.
- A write that exits with a code other than zero joins the list too, because the engine cannot tell how much of it happened. The undo must be safe when nothing happened.
- The undo gets the same key as its write.
- If `main` fails, the engine runs the undos in reverse order of the writes, before `finish`.
- Each undo is a recorded step named `undo:<write step>`, so a replay after a crash during the undos reads the finished ones and runs the rest.
- An undo that fails does not stop the other undos. The error of the run joins the errors and names each undone step.

No undo runs:

- On a success.
- On a cancel (a resume continues the run).
- On a stop by `stop_on_rc`.
- When only `finish` fails.
- When the failure comes from the timeout of the context of the run. The result does not say so.

### `agent`

- An `agent` call must name a `model`. A call without it fails at its line.
- `resume` of an `agent` call is the session of an earlier agent, such as `impl.session`.
- `skill` of an `agent` call is the name of a skill folder, such as `"lint-pass"`. The agent CLI loads the skill before the first turn of the model, so the step does not rest on a choice of the model. The adapter puts its own skill-load line first in the prompt: for Claude Code the line is `/beehest-skills:<name>`. The step gets the skill like a skill that its prompt declares. An empty text is no skill. `beehest check workflow` refuses a name that is no folder name. A step with `skill` on a runner whose agent has no skill-load line (Codex and OpenCode) does not start: the message names the runner. The dry run gives every runner a line.
- `at` of an `agent` call is the `head` that a `pr_fetch` of the same run returned. The step works in a fresh read-only checkout at that commit, and the engine discards the checkout when the step ends. The call needs `edits = False`. The engine refuses any other commit, so a run cannot read a head that an earlier run fetched. A replay makes the checkout at the same commit, also when the pull request moved.
- The call takes a `pin`, a commit id such as `check.head`, and starts only when the head of the worktree equals it.
- `sole_output` of an `agent` call names one of its `outputs` that may stand alone. When the agent writes a text in it that is not blank, the agent may leave out every other output, and each one that it left out is an empty text. When the text is blank, every output is required as usual. An output that the agent does write is still checked. The engine reads the sole output first, so a value that is not text fails with its name. The keyword needs `outputs` as a list of names. The example uses it for `hold`: a lane that asks the owner a question has no title and no report to give.
- `output_check` of an `agent` call is a function of one argument, the result of the step. It returns an empty text for good outputs, else what is wrong with them. The engine calls it in the read step, after it reads the declared outputs, so a reason refuses the output file as a missing output does: the next try of `output_tries` corrects it, and with no try left the run fails with the reason. A resume of the engine reads the recorded result and does not call it again. The function reads the result only: a call to a builtin other than `struct` fails. A reason of blanks is no reason, and `committed` of the result is false there, because the engine commits later. The keyword needs `outputs`. A step that a cap stopped wrote no outputs, so it is not called. The review loop uses it for the lists of its ledger.
- The call takes one free `label`, a text that shows in `beehest status`. A label never changes what the step does. `edits = False` makes the step read-only and puts it on the review queue.
- A step with `edits = True` in a project with a repository may write `commit_subject` and `commit_body` in its output file. After the read step, the engine commits in the step `<name>/commit`: it stages by name each path that the step changed and commits with the `user.name` and `user.email` of the clone, which it reads before the agent starts. In a project with a forge, a clone that lacks one of the two stops the first agent step that reads it, before the agent starts, and `beehest resume` goes on after you set both. In a project with no forge, and in a run that already recorded the missing identity, the commit gets `beehest <beehest@localhost>`. The step makes no commit when it wrote no subject or changed no path. `commit_subject` is one line of text that is not empty. The engine removes the attribution lines of the returned subject and body, as from a commit of the agent (next item). Then it refuses a message from which `git interpret-trailers --parse` reads a trailer, such as `Signed-off-by`, as a bad output file, so the next try of `output_tries` corrects it. Git reads no trailer in a last paragraph that mixes a trailer with prose, so such a line stays in the commit. The engine takes the start mark for each such step, so an untracked file that was there at the start is not staged, and a tracked file that was already changed at the start is staged only when the step changed it further (its content, its executable bit or its link target). If the step crashed after the commit and before its record, the replay finds the commit by its parent, the head that the agent left, and returns that commit as `head_sha` with `committed` true. The address `beehest@localhost` is no owner address, so the guards of `merge` and of `hand_off` refuse a pull request of ours that holds such a commit.
- When an `agent` step in a project with a repository ends, the engine removes the attribution lines of each new commit before it records the head. An attribution line is, after any blank space and in any case, a line that starts with `Co-Authored-By:` or `Claude-Session:` (blanks can stand before the colon), or a line that is only `Generated with [name](address)`, with or without the robot sign in front. The indented lines that continue a `Co-Authored-By` or `Claude-Session` line go with it. A line of prose that starts with `Co-Authored-By:` goes too. When the first line of a message is one, or no text is left, the subject is `chore: commit of step agent:<label>#<n>`, with the name under which the step is recorded. A call with no `label` gives `agent#<n>`. A commit with no such line keeps its id, its message, its author, its dates and its signature. A commit with such a line is written again, so its id changes and its signature is removed. Each commit above it changes its id and loses its signature too, and keeps its message. A pin on an old id then fails, and a `push` of an old id sends the old message, so do not keep the id of such a commit. The line of a person, such as the `Co-Authored-By` line of a pair, goes too from a commit that is not pushed. A new commit is one on no remote branch, on no tag of the remote, on no branch or tag that a push of beehest sent, and not on the base branch of a round. In a clone with no remote ref and no base, the head at the start of the step is the floor. A commit on a remote is never written again. The step that starts next does the same for the commits of a run that ended with an error. A commit of the agent otherwise keeps the name and the email that git gave it.
- The call takes no `kind`, `lane`, `rounds`, `follow_ups` or `require_skills`. `beehest check workflow` refuses each one by name, for example "agent takes no argument kind".
- The result of the call has the field `skills`: the list of the skills that the agent called, in the order of the calls. The list is a record of what the agent did. To make a step use a skill, use the `skill` keyword, which loads the skill before the first turn. A test of the list does not make the agent call the skill.
- In a dry run, the fake agent reports each skill that the workflow requires. The dry run reads the syntax tree of the workflow file and of the files it loads, and runs no code. It parses these files again for this: it does not reuse the parse of `beehest check workflow`.
- A skill is required when an `if` tests a text literal with `in` or `not in` against `<expression>.skills`, and the branch that runs when the skill is missing has a call of `fail(...)` as one of its own statements. Either quote style, `not`, `not not` and parentheses around the test count. The two usual forms are `"x" not in r.skills` with `fail` in the `if` branch, and `"x" in r.skills` with `fail` in the `else` branch. A name that the same function binds only from `<expression>.skills` (`called = r.skills`) counts in place of `<expression>.skills`. Each function is its own scope: a name from another function, a parameter, a loop variable and a name that the function binds again to something else do not count. A test inside a helper function counts.
- The tested name can also be `<expression>.vars["key"]` with a text literal as the key. The dry run then reports the text that the key holds in the vars of the dry run, and no skill when the key is missing or holds no text.
- A forbid check does not count: `if "x" in r.skills: fail(...)` requires nothing, so the fake agent does not report `x`.
- The dry run does not follow these forms, and a workflow that needs the skill through one of them stops the dry run with its own refusal: a bool bound to the membership (`ok = "x" in r.skills`), `r.skills.count("x")`, a comprehension over the skills, an index such as `r["skills"]`, a skill name held in a constant (`n = "x"`), two tests joined with `and` or `or`, a `fail` that is not a statement of the branch itself (for example inside a deeper `if`), and a helper that takes the name as an argument (`def need(r, name)`). Write the literal in the test of the `if`: `"lint-pass" not in r.skills`.
- A check under `if False` still counts. A check in a loaded function that the step never calls still counts. The dry run reads the text of the functions and does not follow calls.

### `beehest check workflow`

`beehest check workflow [file]` reads `workflow.star` by default. It prints one line for each problem as `file:line:col: text`, then the count. It runs no workflow code.

| Exit code | Case |
| --- | --- |
| 0 | A valid file. |
| 1 | Problems. |
| 2 | A file cannot be read or parsed. |

It checks that:

- the file and every file it loads parse, and each name in them is defined;
- no two files load each other (the error shows the path as `a -> b -> a`);
- each `load` names a file in the folder of the workflow or a library in the binary;
- the file defines `main`.

#### Keywords and result fields

- Each builtin call is checked against one table of keywords, which the run also reads (`internal/workflow/signature.go`). The check reports an unknown keyword, a missing required keyword, and a literal value that is not one of the listed values.
- For a name bound once in a function by `x = <builtin>(...)`, the check reports `x.<field>` when the result of that builtin has no such field. The fields come from a second table (`internal/workflow/results.go`). A test fails when a field in the table and a field that the run returns differ.
- For an `agent` call, its literal `outputs` are fields too. A dict of outputs gives its text keys as fields. An `agent` call whose outputs are neither a list of text literals nor a dict is left to the run. The check compiles every schema of a literal dict, so a schema that is not valid or that has a `$ref` outside itself fails the check. A keyword that no vocabulary of JSON Schema 2020-12 defines, such as `minimun`, also fails it, and the error names the keyword. The keyword `format` is an annotation: it never refuses a value.
- A name bound more than once, or bound again as a parameter of a nested def or lambda, is left to the run.

#### Item fields

- The first parameter of `main`, of `finish` and of each function that a literal spawn entry names counts as the item when the function binds it once.
- The check reports `<param>.<name>` when the name is not an item field: `id`, `title` or `body`, the same for every tracker.
- A helper function that receives the item is not tracked, and neither is a function in a loaded file.
- A missing prompt file, or a field that the item lacks, fails the step when it runs, with the file, the line and the column of the call.

#### The dry run and the fixture

`beehest check workflow --dry-run` runs the file for one item over fakes. Every agent call ends as done, every review approves, and every gate passes.

A dry run walks one run. For a round item (`--item round/<base>`) it walks pass 0, which ends at `next_pass` and starts no pass after it. `--dry-run-pass <n>` walks pass `n` of a new round instead, over a pass row that carries no state. It needs `--dry-run`, and the item must be a round item for `n` above 0. A negative `n`, an `n` above 0 for an item that is no round item, and the flag without `--dry-run` each exit 2 with a message that names the fix.

A dry run takes no real time at a `sleep`, a `wait` or a `recv`. A call with no entry in the fixture times out at once, with `timed_out` true. A `wait` with no `timeout` and no entry hangs for ever in a real run, so a dry run refuses it and says that it has no deadline.

`--fixture <file.json>` scripts the result of each agent call, gate call, wait call and recv call. It needs `--dry-run`; without it the command exits 2.

```json
{
  "agent:review": [{"outputs": {"verdict": "changes"}}, {"outputs": {"verdict": "changes"}}, {"outputs": {"verdict": "approve"}}],
  "agent:fix": {},
  "gate:check": [{"passed": false}, {"passed": true}],
  "wait:ask": {"answer": "go"},
  "recv:got": {"value": "x"}
}
```

- A key is the builtin (`agent`, `gate`, `wait` or `recv`) for a call with no name, or `agent:<name>`, `gate:<name>`, `wait:<name>` or `recv:<name>` for the call with that name. Any other key is refused when the file loads, and so is `merge`: the gate of a merge is not scripted and always passes.
- A key holds a list with one result for each call of that key, in order, or one object that every call of that key takes.
- An agent result is `{"outputs": {"<output>": <value>}}`. The value is text for an output of the list form and any JSON value for an output with a schema; the dry run checks it against the schema as the real run does. An output with a schema and no value gets the first member of its `enum`, else its `const`, else the zero of its first type. A gate result is `{"passed": <bool>}`; a gate that does not pass is red with one failed step. A result with no `passed` field passes. A wait result is `{"answer": "<text>", "timed_out": <bool>}`, and a recv result is `{"value": <JSON>, "timed_out": <bool>}`; `timed_out` is false unless the result sets it. An output that the result does not name keeps its base value. An output that the call does not declare fails the run and names the file, the key, the call number and the declared outputs.
- With a fixture, an agent call or a gate call whose key the file does not list fails the run and names the keys of the file. A wait or a recv that the file does not list takes the default above. A call past the end of a list fails the run. A result that no call used fails the run at its end, with the text `never made`.
- An unknown key, an unknown field, a value of the wrong type and a name that an object of the file holds twice exit 2 and name the file. The message for a call with no entry says to add its key to the file.

### Examples

#### `examples/remediation/`

One workflow written in this form, with five prompt files. The method lives in that folder. Some of its rules are still builtins in Go ([#456](https://github.com/tobocop2/beehest/issues/456)). The steps:

1. A plan.
2. An implement step.
3. A review and fix loop of up to `fix_rounds + 1` candidates. Before each candidate, up to three scoped fixes and scoped reviews run with no gate. Each candidate gets the gate on the base, the checks before review, the mutation step and one full review, in that order.
4. A wait for the owner.
5. A settle step.
6. A merge step.

The entry `main` runs the round for a round item, which has the field `id` only. It runs the pipeline for a tracker item, which has a `title`. So `beehest run <item>` on a stopped item starts a new attempt of its pipeline, and the next pass of the round reads that run. The round lands only the children that it started itself, so the owner lands an approved head of such an attempt. The new attempt takes the base of the last run of the same item, which the spawn of the round gave. So a worktree that someone removed is cut where the children of the round are cut, and the pull request targets the same base.

#### The review skill of the sweep step of `examples/remediation/`

The workflow names no skill. The project names it.

- The project file sets `vars.review_skill`: the name of a skill, such as `"your-review-skill"`. A run with no such key, or a value that is not a text that is not blank, is refused before the first agent starts. The message names the key.
- The prompts name the skill with `{{ skill .facts.vars.review_skill }}`, so the agent of the step can load it from the config folder of the runner (see [the skills of a step](sandbox.md#the-skills-of-a-step)).
- The engine starts the review sweep as the step `implement-sweep`, right after the implement step. The step has `skill = project.vars["review_skill"]`, so the agent CLI loads the skill first. No check rests on an agent that chooses to call a skill.
- The sweep has the runner and the sandbox of the implement step, and it resumes the session of that step. It may edit, and its prompt `prompts/sweep.md` orders it to commit each fix and to write the report again.
- The engine pushes the head of the sweep, not the head of the implement step. The review loop starts from the sweep.
- A sweep on a runner with no skill-load line does not start. The message names the runner.
- The example refuses at the start of the lane, before the plan agent, when the runner that vars.round.steps.implement names has no skill-load line. It reads the fact `runners.<name>.loads_skills`. It also refuses at the start of the lane when vars.round.steps.implement.fallback names such a runner, because the sweep step passes that fallback. A step on the pool, with no runner name, is refused at the sweep step, because the pool picks the runner at run time. The dry run with `--project` reads the runners of the config and refuses the same way. `beehest check workflow` without `--dry-run` runs no facts step, so it cannot check a runner. Neither can resolve a runner that the pool picks at run time.

#### Private names in the public text of `examples/remediation/`

The project file can set `vars.private_names`: a list of names that no public text may hold, such as the name of a customer. The default is no name.

- Each name is text, not a pattern, and its case does not count. A name has 4 characters or more, not counting a space, `-`, `_`, `.` and `/`. It has no space at its ends, no backslash and no line break.
- A text matches a name only as you write it. If people also write `Acme Bank` as `acme-bank`, list both.
- The workflow adds the names to `forbid_text` of each issue, comment, review, pull request, hand-off and merge. The merge also reads the commit messages and the pull request body.
- A commit message is public after a push. So before the push of the implement step, of each fix, of the settle step and of a resolved sync, a `messages-<step>` step reads the messages of the commits that the push adds. A message with a name stops the run, and nothing is pushed. A line break in a message counts as a space.
- The refusal gives the commit and the position of the entry. Reword the commit in the folder of the item, which stays, and start the item again as the refusal says. A git error in this step also stops the run.
- The step does not read the commits of the base. If you add a name to the list after a commit with that name was pushed, the next run of the item stops at that commit. The commit is public already, and the engine pushes no rewritten commit, so a person must rewrite the branch by hand.
- The merge reads the title of each pull request again. A title with a name holds that member, and nothing of it merges. A title that changes after the merge is copied into the body of the integration pull request with no check.
- The engine keeps the output of a `messages-<step>` step, which holds the position and the commit and no name and no message.
- The id of an item is the name of its branch. A run of an item whose id holds a name is refused before any agent starts.
- A round is refused before any step when `vars.round.base` or `vars.round.next_base` holds a name, because the branch is public after its first push. This check leaves out each space, `-`, `_`, `.` and `/`, so `Acme Bank` matches `integration/acme-bank-1`.
- No refusal holds the name. The refusal of a branch gives the position of the entry in `vars.private_names`. The refusal of a text gives the position of the pattern in `forbid_text`, where the names follow the patterns of `ATTRIBUTION`: with five of those, the first name is pattern 6.
- A run reads the list when it starts. A name that you add later counts from the next run.
- The project file holds the names, so do not put that file in a public repository. The names of files and the text of a diff are the work of `scripts/name-scan.sh` (see [gate.md](gate.md)).

#### The sweep step of `examples/remediation/`

The engine has no cleanup builtin. The project owns the clean command and the workflow runs it as a host command.

- The project file can set `vars.clean_command`: a list of words, such as `["sh", "/opt/clean-lane.sh"]`. When the build host is another machine, use the absolute path of a script on it: the step gets no files of the repository. A value that is not a list of words that are not blank is refused before the first agent starts. The message names the key.
- When a lane ends, the child run calls `sweep`. It runs `vars.clean_command` as the step `sweep-clean`. The step runs with `host`, so it runs on the build host. The sweep runs no other command: a cleanup of docker volumes belongs in `vars.clean_command`.
- The sweep runs for each end of the lane that returns a value: an approval, a rejection, a hold and a ruling of the owner. It also runs before the `fail` call of the lane for a missing changelog entry.
- The sweep step uses `failure = "return"`. A sweep step that cannot run, such as a step on a host that is gone, puts its error in the `sweep` field as `clean: rc=-1 error: <text>` and does not fail the lane.
- A workflow file cannot catch an error. A lane that the error of an earlier builtin ends, such as a host that is gone at the mutation run, cannot sweep itself. The round sweeps each child run that ended not ok, a cancel too, as the step `sweep-failed-<item>-<n>` (`n` is the pass), one step for each child. A lane that fails on a missing changelog entry has swept already, so it gets a second sweep from the round: the clean command only deletes build output, so a second run is safe. The step uses `failure = "return"`, so a host that is still gone is recorded in the step and does not end the round.
- With no `vars.clean_command`, the sweep runs no command.
- The sweep does not fail the lane.
- The value that the lane returns holds the field `sweep`: the line `clean: rc=<n>` or `clean: not run, vars.clean_command is not set`.

#### The admission step of `examples/remediation/`

The engine has no admission builtin. The tool `remedy admit` owns the rules, and the workflow runs it as a command step.

- The round setting `ledger_dir` is the folder of the lane ledger on the machine that runs the engine. It has no default. With the setting empty, the example runs no admission step and the plan writes no `new_behavior`.
- With the setting set, the plan agent writes the output `new_behavior`. The value `no` says that the item adds no new behavior. Any other value counts as `yes`.
- The step `admit-implement` runs after the plan and before the implement agent: `remedy admit impl --lane implement --key <item id> --state <ledger_dir> --mechanism implement --acceptance <acceptance> --base-result <base_result>`, and `--new-behavior` when the plan did not write `no`. The step has `stop_on_rc = [1, 2]`.
- Exit code 1 holds the lane back, for example for a new behavior with no design row in the ledger. Exit code 2 refuses the lane, for example for an unset `acceptance` or `base_result`. Both end the item with the step name and the lines of the tool, and no agent starts.
- When the review loop ends with a design decision (`replace` or `delete`), the step `ledger-design` runs `remedy ledger add <item id> design design --state <ledger_dir>`. The ledger then holds the design row for the next run of the item.

#### The text rules of `examples/remediation/`

- The list `ATTRIBUTION` holds the patterns that no posted text may match: an issue, a comment, a pull request body or title, and a commit message. The last pattern refuses the word "phase", one space and digits, such as "Phase 2", "Phase 2.1", "phase 2/5" or a quoted log line "Phase 2: build". The check reads lines of text and cannot skip a quoted block, so a verbatim log line with a phase number refuses the post. Forms with two spaces, a hyphen, a hash, a roman number or a number in words ("Phase  2", "Phase-2", "Phase #2", "Phase II", "phase two") and a longer word ("Biphase 2") pass. A text names a change by its problem, fix and result.
- The round setting `issue_headings` is a list of headings. With the list set, `file_parked` refuses a finding whose body lacks one of them as a whole line, before it files any issue. It checks the findings of the settle step and the uncaused reds of the lanes. With the list empty, the check is off. With the list set, the prompts of the implement, fix and settle agents name the same headings from the same setting and tell them to write each one as a whole line. With the list empty, the prompts do not mention the setting. Do not list the heading "How it was found": the filing step appends it after the check.
- The lane report check of `remedy report` refuses the term "end to end" in a report that has no line that names the real server and no line that names the real model. The words of the term may be split by spaces, hyphens or a line break; the short form "e2e" is not read. A line names the real server when it holds "real server" and no negation ("no", "not", "never", "without", "neither", "nor" or "n't") before the words. A negation after the words does not count: "The real server was not reachable." names the real server. A negation in an earlier sentence does not count either: a full stop ends its reach, so "No mocks. A real server answered." names the real server. One line may name both. A report that uses a fake server names the fake and does not use the term. The check reads the words of the report, not the run.

#### The mutation step of `examples/remediation/`

The engine has no mutation builtin. The project owns the tool and the workflow runs it as a host command.

- The project file sets `vars.mutation_command`: a list of words, such as `["sh", "scripts/mutation-pr.sh"]`. A run with no such key, or a value that is not a list of words, is refused before the first agent starts. The message names the key.
- After the gate and the checks before review of each candidate pass, `check_mutation` runs the command with `host` and `slots = "mutation"`. It adds one word at the end: the base ref, `origin/` and the base of the round (`vars.round.base`). The command mutates only the lines that differ from that ref.
- When `host` is another machine, the command runs in a new clone at the commit that the gate tested, so it can be a script of the repository. The record of the step names the commit.
- The `host` block of the project lists the class: `slots = {"mutation": 1}`.
- The command exits with code 0 when the head is clean, and with another code when the run fails. A run that applied no mutant is a failed run, and the command says so.
- A failed run prints one finding per line on its standard output, as `finding: path:line: text`, for example `finding: internal/cli/check.go:112: a mutant lived: CONDITIONALS_NEGATION`. The output of a failed host job is the end of its log, so it can hold other lines of the tool, such as the `KILLED <TYPE> at file:line:col` lines of gremlins. Only a line that starts with the literal prefix `finding: ` is a finding, and the finding is the text after the prefix. A failed run with no such line gives one finding: its exit code and the end of its log, the last 20 non-blank lines at most.
- A failed run that prints no line, or a failed job whose log cannot be read, gives one finding with its exit code.
- A run that ended before it judged the change, such as a run that passed its time limit, has no verdict. It is not green and not red, and no fix agent reads it. Such a run exits with a code other than 0, prints no `finding: ` line, and its last line that starts with `mutation-pr: ` is `mutation-pr: no verdict: <reason>`. A run that prints a finding is a failed run, also when the time ended before the other mutants ran. So a command prints the mutants that it knows to have lived before it prints this line.
- After a run with no verdict, the step runs the command again at the same commit, up to `vars.round.void_reruns` times. Then it asks a person, up to `vars.round.void_asks` times, and each answer runs the command again. The question holds the reason. If `vars.round.hold_people` is set, only those logins can answer. After the last question the item stops with a `REFUSE`.
- An open run that recorded a fix after a run with no verdict replays that fix. Its next run with no verdict follows the rule above.
- A job that succeeded and whose log cannot be read gives one finding that says the log could not be read. It does not say that the log is cut, because the fault is the host, not the command.

#### The CI wait of `examples/remediation/`

The wait is off unless the project file sets `vars.ci_wait`. A project with no CI would stop at the cap on every item if the wait were on by default.

- `vars.ci_wait` is a dict with three keys: `require`, a list of the check names that CI must post (it can be empty); `every`, the time between two reads, a whole number and one unit such as `"90s"`, `"3m"` or `"1h"`; and `rounds`, the most reads, from 1 to 100. A value of another form is refused before the first agent starts, and the message names `vars.ci_wait`.
- With the key set, each candidate runs the wait after the gate and before the mutation run. The head is pushed before the gate, so the CI runs while the gate runs.
- The wait reads the CI of the pull request of the run with `pull_checks`, and sleeps `every` between two reads. It never sleeps after the last read. The judgement is the `state` that `pr_checks` returns: the example counts no check itself.
- A `success` goes on to the mutation run. A `failure` goes to the fix step as a finding that lists each failing check with its conclusion and link. A check fails when its bucket is not `pass`, `pending` or `skipping`, so a bucket that the forge adds later is in the list. A status of the engine is never in the list.
- A state that is still `pending` at the last read ends the run with a `REFUSE` that names the pending and the missing checks. The count of reads is for each candidate.
- The pull request is a draft during this wait. If the CI of the project runs no job on a draft, its checks are all skipped and the state stays `pending`, so the wait ends with that `REFUSE`. Leave out `vars.ci_wait` in such a project.
- A failed read ends the run with the error of the read.
- The findings go to the fix lane in the place of the report of a red gate. The loop starts no review on that head. The loop gates the fixed head and runs the mutation step again.
- With exit code 0 the step reads the output for two things: whether the log is whole, and whether it reports a lived mutant. A log is whole when its last line that starts with `mutation-pr: ` is the end marker, the `printed` number of the marker equals the number of lines that start with `mutation-pr: lived `, and a result line comes before the marker. A cut log is not a pass, whatever the exit code: the fix lane gets one finding that names the end marker. A command that prints no result line, such as a bare run of a mutation tool with no target, prints a cut log. A whole log with a lived mutant is not a pass either: a counts line with `lived` above 0, or a line that starts with `mutation-pr: lived `, at exit code 0 gives one finding that says a lived mutant must give another exit code than 0. A number in a result line is made of the ten ASCII digits and has at most 9 digits, so any other number makes the log cut. A run with another exit code than 0 gives its findings as above, and its log may be whole or cut.
- The step never decides "not applicable" or "no candidate". The command decides them and prints the result line. A whole log with one of them and exit code 0 passes.
- A timeout is not a kill, and a suspicious mutant is not a kill.
- The step line of `beehest status <run id>` shows the four numbers of the counts line as `applied`, `killed`, `lived` and `timed_out`, for a whole log with a counts line. The same numbers show for gremlins and for mutmut, because both targets print the same counts line. The Go package `internal/mutation` reads them with the rules of this section, and a test runs it over every log of `examples/remediation/mutation_logs/` beside the step. A step with exit code 0 and text on its standard error shows no numbers, because the step then says that the log could not be read.
- A dry run answers a command in the slot class `mutation` with a whole log: `mutation-pr: not applicable: dry run` and the end marker. So the dry run passes the mutation step.
- The record of a command in a slot class names the class, so the dry run line of such a step shows `"class":"<name>"` in its output.

**The contract of the command.** Any target prints these lines on its standard output, whatever the tool under it. The step reads no file of the tool.

- A result line: `mutation-pr: not applicable: <reason>`, `mutation-pr: no candidate: <reason>`, or the counts line `mutation-pr: applied=N killed=K lived=L timed_out=T`.
- For each lived mutant, a line `finding: <file>:<line>: a mutant lived: <mutator>` and a line `mutation-pr: lived <file>:<line> <mutator>`.
- The end marker `mutation-pr: end count=N printed=P` as the last line that starts with `mutation-pr: `.
- In place of the end marker, for a run that ended before it judged the change: `mutation-pr: no verdict: <reason>`. A person reads the reason. When the time ended, it names the time limit, the package and the step that used the time. In every other case it says why the run could not judge the change.
- An exit code other than 0 when a mutant lived or the run failed.

A tool that names no mutator for a mutant prints its own key for the mutant in the place of the mutator.

A project with another mutation tool sets another command. This repository uses `scripts/mutation-pr.sh`, which `make mutation-pr BASE=<ref>` also runs. Its results:

- A diff with no Go source change prints `mutation-pr: not applicable: <reason>` and exits with code 0. This path needs git only.
- A diff whose changed non-test lines hold no operator that gremlins mutates prints `mutation-pr: no candidate: <reason>` and exits with code 0. This run prints no counts line, because a counts line with `applied=0` is a failed run. The merged report of gremlins lists every mutant of the changed folders and marks each one that is not on a changed line as skipped. A path mismatch also marks every mutant skipped. So the script reads "no candidate" from an all-skipped report only after three checks: the script runs in the top folder of the repository, which is also the module root; each file that the report names exists under that folder; and the mutants that the report does not skip are exactly the mutants on the changed lines of the diff. To get those lines, the script runs, in the folder of each start, the diff that gremlins v0.8.0 runs there: `git diff --relative --merge-base`. So a git setting such as `diff.renames` acts on both alike. Each added line of that diff is a changed line, and so is each line of a file that git does not track.
- A report that fails one of these checks fails the run: its paths or its changed lines do not match the diff.
- A run that applied no mutant fails in every other case: an empty report, or mutants on changed lines that are all not covered.
- Gremlins reports LIVED only for a test run that exits 0. It reports a run that a signal ends, a run that does not start and a test binary that does not run as ERRORED. So the script reads the status that gremlins writes in its report and keeps no record of its own.
- A run with lived mutants fails. For each lived mutant, at most 50, it prints one `finding: ` line and one marker line, `mutation-pr: lived <file>:<line> <mutator>`. A summary line follows, with the full count and the number of finding lines printed.
- An ERRORED mutant is an error of the run and not a weak test. It prints `mutation-pr: run error <file>:<line> <mutator>: <reason>`, at most 50, and no finding. The counts line does not count the mutant as applied. The run fails.
- The end marker `mutation-pr: end count=N printed=P` is the last `mutation-pr:` line of each run that prints a result line: "not applicable", "no candidate" or the counts line. N is the number of lived mutants, and P is the number of marker lines. Both are 0 when no mutant lived. A run that stops before its result line prints no end marker.
- The script gives the git of gremlins the settings `diff.noprefix=false` and `diff.mnemonicPrefix=false`, so a repository that sets `diff.noprefix` gets the same result.
- Gremlins has no package filter, so the script starts it once for each folder that holds a changed non-test Go file. A folder below another changed folder is dropped, a folder that the diff deleted is dropped, and a changed file in the module root gives one start on the module root. The coverage run and the mutants of a start cover that folder only. A start on a folder runs there with `diff.relative=true`, and the script prefixes the file names of its report with the folder, so the checks read paths from the module root. A diff with no folder left prints `no candidate`.
- Gremlins v0.8.0 ends a start with status 20 when `--diff` changed Go files but none of them is a file the run walked, for example a file under `testdata` (the exit codes in its `unleash` usage page). The base run gave a report with every mutant skipped. The script maps status 20, and no other status, to the same result as that report: `mutation-pr: no candidate: gremlins walked none of the changed Go files in <folders>`, the end marker with count 0, and exit code 0. A start with status 20 adds no report. If another start has a report, the run goes on with that report. If no start has a report, a start with status 20 gives no candidate, also when another start wrote no report. Gremlins ends a start with status 19 when every mutant ended TIMED OUT, ERRORED or NOT VIABLE, and it writes the report first. The script reads the report of status 19 as that of status 0, so the run ends as the counts decide: all TIMED OUT passes, and all NOT VIABLE or all ERRORED fails with `no mutant was applied`, after one run error line for each ERRORED mutant. A status above 128 means that a signal ended gremlins, so the run has no verdict. gremlins also shuts down on SIGINT and SIGTERM by itself, says `Shutting down gracefully` and ends with status 130 and no report, so that line of its output gives no verdict too. A signal to the script itself ends the run with no verdict. Every other non-zero status prints `mutation-pr: gremlins exited with status N` and ends with that code.
- A run with no verdict keeps the report of each folder whose mutants all have a verdict, and in `internal/flow` each mutant that the second part judged killed, lived, timed out or not viable. The next run of the same commit against the same base does not judge them again. The files are in `beehest-mutation` in the cache folder of the user (`XDG_CACHE_HOME`, or `~/.cache`). Every other end of the run removes them, and a tree with a change that is not committed keeps none. gremlins has no such store of its own, so a folder that did not finish starts again. It ends the test run of a mutant at its first failed test.
- `MUTATION_TIMEOUT` is one deadline for the whole run. Each start gets the time that is left, and a start with no time left ends the run with no verdict, and the reason names its folder. The script also adds `-timeout=<limit>s` to `GOFLAGS`, because the coverage run of gremlins sets no `-timeout` and `go test` stops it after 10 minutes. The test run of each mutant sets its own `-timeout`.
- A run that exceeds `MUTATION_TIMEOUT` has no verdict. It prints `mutation-pr: no verdict: the run exceeded MUTATION_TIMEOUT=<limit>s <where>` and exits with code 1. The last part names the folder and one of four places: before the start, the coverage run, the test runs of the mutants, or the runs of every test of `internal/flow`. Before that line, the run prints the lived mutants of each folder that it finished. A mutant of the folder that the time limit stopped gives no finding.
- The suite of `internal/flow` alone can take longer than the limit, so a start on that folder, or on a folder below it, has two parts. First gremlins runs with the tests of the test files that the diff changes. A mutant that these tests kill is killed. Then each mutant that is left, because it lived or was not reached, runs alone against every test of its package, with the option `--mutant` of gremlins, which makes no coverage run. Only this run can say that the mutant lived. It runs 16 tests at once, because the tests of that folder wait more than they compute: on a host with 4 cores the whole suite took 1474 seconds with 16 at once.
- A mutant that times out in the first part runs once more before the second part: alone, against the same tests, with a limit of 10 minutes. If it times out again, and the same tests pass on the code without the mutant in 5 minutes or less, it counts as timed out, and that is a pass. If the changed tests kill it, it is killed. In every other case the second part judges it. If less than 10 minutes of `MUTATION_TIMEOUT` are left, a mutant that never ends gets no verdict.
- In the second part, a failed test alone proves nothing: it can fail without the mutant, or because of the tests that run beside it. So the tests that failed run twice more without the other tests, also with 16 tests at once: with the mutant, and on the code without it. The mutant is killed only when they fail with it and pass without it. If the output named no test, one clean run of every test of the package takes the place of both runs.
- If the clean run fails, the run stops with one finding that names the tests, and no later mutant runs. If the tests pass with the mutant when they run without the other tests, the mutant is not judged.
- A mutant that is not judged, because of its tests or because of the time limit, prints `mutation-pr: not judged <file>:<line> <mutator>`. The run then has no verdict, and the reason gives the number of such mutants. When no mutant ran out of time, the reason is `tests of internal/flow fail beside other tests and pass without them`.
- `MUTATION_TIMEOUT` accepts only a positive whole number of seconds. Any other value fails before the run starts.
- With no `MUTATION_TIMEOUT`, the limit is 3600 seconds when the diff changes a non-test Go file in `internal/flow` or below it, and 1200 seconds otherwise. On a host with 4 cores, a run over 5 mutants, 4 of them in `internal/flow`, took 177 seconds, because the changed tests killed all of them. In the second part, one mutant takes up to one run of the whole suite, and a mutant that makes a test wait with no end takes all of the time that is left. The same change without its tests ended that way on that host: 1 of 5 mutants judged, 4 named as not judged, no verdict after 3601 seconds.
- The file `.gremlins.yaml` at the module root sets 4 gremlins workers for `make mutation`, `make mutation-pr` and a direct run. Gremlins starts one worker for each core by default, and each worker runs a test binary that runs tests in parallel. On a 16-core host that load made the mutants of `internal/flow` time out. To change the count, edit that file.

`examples/remediation/CONFORMANCE.md` has one row for each rule of the method, with its home (`core`, `file`, `skill` or `drop`) and its status (`gap`, `expressed`, `partly`, `proven` or `n/a`). A row moves to `proven` when a behavior test runs it. A test in `examples/remediation` fails when:

- an ID repeats;
- a home or status is not one of the allowed words;
- an `expressed` row names a builtin call that the example and its library do not hold;
- a `proven` row names no test;
- the file cites a test name, in any column or in the prose, that no `_test.go` file of the repository declares as a top-level function. A citation `TestX/sub` checks `TestX` only;
- the sentence `The table has <n> rows.` names another count than the table holds;
- the file `examples/remediation/METHOD_PIN` is not one line `skill_commit <40 hex>`, or the sentence `Method pin: <40 hex>.` of the table names another commit. The pin is the last commit of the skill that a row audit covered. The test cannot read the skill, so it does not check that the skill has the commit.

#### `examples/research/`

A workflow for work that is not code, with no forge and no gate. The environment variables `RESEARCH_TOOLS` and `RESEARCH_OUT` name the tools folder and the report folder. The scripts are POSIX shell, and `check.sh` uses `curl`, because the engine code may not import `net/http`.

The steps:

1. A `scope` agent writes up to five sub-questions as the output `questions`, one on each line.
2. One `research` agent for each sub-question writes `notes/<n>.md` in the work folder. Every line of a notes file is a claim, except a blank line and a heading. Each claim ends with one or more `[source: <URL>]` tags. The step has `subagents = True`, so the agent can read several sources at the same time. The step itself writes the file. No other step of the workflow starts a subagent.
3. The `command` step `check` runs `tools/check.sh`.
4. A `summary` agent writes a short summary of the notes.
5. A fresh `review` agent, with the outputs `verdict` and `open` and `output_tries = 2`, tries to refute the notes, and checks that the summary states only what the notes state. Any text in `open` keeps the loop going.
6. The `report` step runs `tools/report.sh`.

`tools/check.sh` exit codes:

| Code | Case |
| --- | --- |
| 1 | A claim with no source, or a URL that does not answer. The engine sends only the files named in its output back to `research`. Also when the total time passes after a source failed: it prints the failures found so far. |
| 2 | It cannot run: no network (no source answers, and a known address does not answer either; `CHECK_PROBE` sets that address), no `curl`, a limit that is not a whole number, a notes file with no sub-question (the workflow passes the number of sub-questions in `CHECK_QUESTIONS`, so `notes/6.md` with two sub-questions stops the item at once), or the total time passed before any source failed. |

- Each fetch has a connect timeout and a time limit, and a run reads at most 40 URLs.
- The check has three passes. The step has `stop_on_rc = [2]` on the first two passes and `stop_on_rc = [1, 2]` on the third. The third failing pass, or a check that cannot run, ends the item with the output of the check.

The review loop:

- Any open finding gives the verdict `changes`, and a `revise` agent and a new check follow.
- After each `revise` step and its check, the `summary` agent runs again with the findings, so each review reads a summary of the notes it reviews.
- The loop ends at the first review with no finding, or after the third review.
- The reviewer also writes the text of its findings as the output `open` of the verdict file, and the report uses that text.

The report:

- `tools/report.sh` writes `<RESEARCH_OUT>/<item id>.md`, which starts with the summary.
- When the third review still finds a problem, it writes `<RESEARCH_OUT>/<item id>-unreviewed.md` with the open findings on top, and exits with code 3. That code is in `stop_on_rc` of the step, so `beehest status` shows `stopped at command:report#<n> rc 3` and not a plain success.

The review loop `review_fix.star` of the remediation example does not fit this workflow:

- Its fix step needs an implementer agent and goes on in the session of the last lane.
- It needs a model for each of its steps, and it sets its own forbidden commands for code.
- Its loop goes back to one fix step, while the notes come from one agent for each sub-question, and a failed check goes back to the research step of each file that failed.

#### `examples/desk/`

A refund desk for casework with no code change. Two workflow files share a policy table (`policy.star`) and a clerk step (`clerk.star`).

`workflow.star` runs a shift:

- The intake scripts read the email and chat channels and mask personal data. Each new message becomes a case item that runs in its own run.
- The clerk agent has no edits and no write, and it proposes an intent.
- The workflow checks the intent against the policy row, asks the system of record for eligibility, and approves by the tier. A contain tier approves under its limit, and otherwise holds the case with `wait`.
- The saga is a list of `write` calls with a read-back and an undo, so a failed reply undoes the credit.
- A refusal goes to the exception queue by its reason code.

`eval.star` scores an intent against a gold set with a cost-weighted confusion matrix, and compares the judge agent with the people who graded the same replies. Its result is a proposal for a tier change, never the change.

The example runs its cases one after the other, because two runs that start together can fail on the git config lock when each makes its work folder.

`examples/desk/tests/run.sh` tests the scripts against stand-ins for `curl` and `sendmail`. The scripts `desk*.txt` in `cmd/beehest/testdata/e2e` run both workflows with a fake agent.

#### `examples/incident/`

An incident desk. `workflow.star` has two entries:

- `main` is a watch. It reads the alert spool, opens one child item for each alert, and starts one run of `incident` for each.
- `incident` pages the first role, reads the diagnostics with GET calls, and asks the `analyst` agent (no edits, no write, forbidden command kinds) for one mitigation.

`policy.star` holds the runbook table. Each row has a risk (`safe` or `risky`) and a verify time.

- The desk checks the proposal against the table, then pages the roles of the chain for the severity one after the other.
- Each role has an answer deadline, set as the `timeout` of a `wait`, so a restart keeps the question and the deadline.
- A safe row runs when at least one role was paged and nobody answered in time.
- A risky row never runs without an approval.
- If every page fails, nobody was reached. The desk holds the incident for a person and runs nothing.

The saga saves the earlier state, runs the mitigation under an idempotency key, and checks the health of the service. A failed write or a failed health check calls the rollback script, and the text of the handoff states whether the restore worked. The `postmortem` agent drafts a postmortem from the timeline file.

The ops API (`OPS_API`) is the one part that the example does not ship. `examples/incident/tests/run.sh` tests the scripts against a stand-in for `curl`. The scripts `incident*.txt` in `cmd/beehest/testdata/e2e` run the workflow with a fake agent.

#### `examples/research-desk/`

A research desk. The item is a question, and the result is one report page on a wiki.

1. A planner agent splits the question into sections. The plan is kept in a store of plain files (`tools/store.sh`), so a run on an item that has a plan keeps it.
2. For each section, the question run searches by script and spawns one source run for each source. A source run fetches the page and spawns a claims run. A claims run is a reader agent that extracts claims with exact quotes. `tools/claims.sh` tests each quote against the page snapshot. It refuses a quote that holds a newline or a tab, because the snapshot is searched line by line. Each run gathers the runs it spawned, so the tree is three levels deep: the question, the sources, the claims. The default `max_spawn_depth` of 3 allows it.
3. A fresh judge agent in the question run grades the claims of all the sources. It also gets one planted false claim: a judge that accepts it is void, and no verdict is recorded.
4. A writer agent writes the section from the supported claims.
5. The program gate `tools/cites.sh` needs a cite of a supported claim in every paragraph, and a whole number of a cited quote for every number.
6. An abstract agent follows.
7. A person reviews the draft with `wait`: `approve`, or `redo N: a note`, which runs section N again as a new generation.
8. After the approval, the program gate `tools/staleness.sh` reads every cited page again. It fails when a quote left its page, or when it tested no quote.
9. `tools/publish.sh` writes the page with a key from the run and the hash of the report, then reads it back and compares the hash.

- The review and the budget pause have a `timeout`. On a timeout (`timed_out` in the result of `wait`), the run fails with the reason, and the plan and the finished sections stay in the store. `beehest resume <item>` and a new `beehest run` continue at the same wait (`research-desk-recover.txt`).
- A call counter in the store caps the agent calls of one item.
- The scripts `research-desk*.txt` in `cmd/beehest/testdata/e2e` run the workflow with a fake agent and a stand-in for `curl`. `research-desk-tools.txt` runs the scripts of `tools/` alone.

#### `examples/approvals/`

An approval desk. One item is one request for sign-offs on a document.

`policy.star` holds the quorum as data. For each kind of document it holds:

- the roles with their members;
- the count each role needs;
- a required flag (a reject from a required role is a veto);
- `min_roles`;
- the window, the extension and the reminder points;
- the people who get the question at the deadline.

The flow:

- `scripts/submit.sh` stores the document in a git repository, and `scripts/open.sh` copies the rule into the ledger.
- `workflow.star` waits for a change in the ledger. The deadline is the `timeout` of a `wait`, so a restart keeps it.
- A sign-off is a message signed with `ssh-keygen -Y sign` (`scripts/sign.sh`). `scripts/intake.sh` verifies it against `allowed_signers` and refuses the rest. A delegation is a signed message too.
- `scripts/tally.sh` and `scripts/tally.jq` read the ledger and give the state: satisfied roles, veto, stale sign-offs and the deadline. A sign-off on an old hash is stale, and the request asks again.
- The extension question is a wait with `to` (the `escalate_to` people), `via` (the issue that holds the answers) and `choices`, so the ledger row of the extension names the login that the forge gave. The sign-offs stay signed files.

The ledger:

- It is a SQLite table with triggers that refuse update and delete.
- Every append takes `flock`, and each row carries the hash of the row before it.
- `scripts/audit.sh` and `audit.star` check the chain and every signature. A cut tail shows only when the verifier passes the head that `scripts/finalize.sh` printed.

The notifier (`NOTIFY_API`) is the one part that the example does not ship. `examples/approvals/tests/run.sh` tests the scripts against a stand-in for `curl`. The scripts `approvals*.txt` in `cmd/beehest/testdata/e2e` run the workflow with a fake agent, including a restart while the run waits and a deadline that passes.

#### `examples/maintenance/`

A weekly job over a list of repositories. A scheduler outside beehest starts `scripts/tick.sh`, because beehest has no schedule.

- The tick syncs a clone, runs `plan.sh`, and files one item for a repository that has news.
- `plan.sh` skips a repository that ran this week, has nothing outdated, has the same fingerprint of updates as the last bump, or has an open bump pull request. A skip costs no run.
- `bump.star` runs one `update` agent step, which runs `apply.sh`. Only an agent step makes the worktree of an item, so a deterministic update needs one.
- Then the project gate runs, and up to two `fix` agent rounds follow. A red result waits with `wait(choices = ["retry", "hold"], timeout = RED_TIMEOUT)`. DBOS keeps the question and the deadline across a restart.
- `pr.sh` pushes the branch and opens a draft pull request.
- The state of the last bump and the run log are files outside the worktrees, because a step cannot read an earlier run and beehest deletes finished runs after seven days.
- `report.star` runs `report.sh` and `post.sh` for the week.
