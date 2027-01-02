# Gate

Part of the [beehest architecture](../architecture.md).

`gate` runs the gate command of a project, on this machine or on its build host, and says whether the tree passed. It gives each gate step one of three states: `pass`, `fail` or `unknown`. A gate is green only when every step is `pass`.

## Gate

### Inputs

`gate` takes three function values:

- the shell,
- the reader of the tree,
- the finder of the build host.

`proc.RunShell` is the shell. It returns both streams in order. For a process that a signal ends, it returns 128 plus the signal number. It keeps the last `model.ReportLimit` bytes of the output, so a command that prints without end does not grow memory.

### Refusals and results

The gate must judge the commit that beehest sends on, so it refuses a tree with uncommitted changes, and a pass on a head or tree that changes during the run. The cases:

| Case | Result |
|---|---|
| The tree has uncommitted changes | Refused |
| The head or the tree changes during the run, and the gate passed | Refused |
| The head or the tree changes during the run, and the gate did not pass | The result stays, and the report names the change |
| A call names a commit in `at`, and the gate reports another head | An error of the step |
| A host job died, went stale, ran past `host.max_run`, or was stopped because the host ran under `host.disk_floor_gb` | Void: every step is `unknown`, and the report says why. A disk stop is a problem of the host, not a failed gate |
| A host job in any state other than succeeded or failed | `ErrNoVerdict`; it never counts as a pass |
| A clone or checkout on the host fails (for example, a head that is not pushed) | A failed gate, never a pass |
| A host request without a `CloneURL` | Refused |
| A `Resume` request without `ResumeHead` | Refused |

### The commit that a gate tests

A gate tests the head of the folder that it gets. Its key, its host job, a reused green result and its record all read the commit from that folder.

- With no `at`, the folder is the worktree of the item.
- With `at`, the folder is a detached checkout of that commit. The engine makes one for each read of the key, for the start of the host job and for the run, and it discards each one at the end. The item folder does not move.

`at` takes only the head that a `pr_fetch` of the same run returned. See `pr_fetch` in [workflow files](workflow-files.md).

### The host command line

A gate on a build host sends one command line that makes the host judge the sent commit. The line does these steps:

1. Make a fresh folder under the login folder. An `EXIT` trap removes it without a change to the exit status.
2. Clone the repository from the `CloneURL` of the request. For a gate with `at`, fetch the commit by its id when the clone lacks it, as it does for a pull request from a fork.
3. Do a detached checkout of the head.
4. Check that the checkout is that head.
5. Run the gate command.

Every word is shell-quoted.

### Submit and resume

`Submit` starts the host job of a request and returns its `Job` (the id and the head) without a wait. A local gate has no host job and gets an empty `Job`.

A request with a `Resume` job id reads that job again and submits none. It must carry `ResumeHead`, the head that the job was submitted with. `Result.Head` is that head.

The engine calls `Submit`, records the `Job`, and then calls `Run` with that `Job` as `Resume` and `ResumeHead`.

### A gate that gave no result

A gate can end with an error and no result: the build host does not answer, refuses the login, has no free disk or misses a program, or the wait for the job fails. The error is the record of the gate, and the run ends with it. The run does not try the gate again by itself. After you repair the cause, `beehest resume` runs the gate again, from the step that failed:

- If `gate:job` failed, the resume submits with the same key. The host returns the job that it already holds, for example when the answer of the submit was lost. It starts a job only when it holds none.
- If `gate` failed, the resume of a project gate waits for the recorded job and submits none.
- A gate with `run` on a build host has no `gate:job` step. The resume submits its job with the same key, so it gets the job that the host still holds.
- If the recorded job was canceled on the host, the resume starts one new job.
- If the same fault is still there, the run ends with the same error, and the next resume tries again.

A merge and a `command` job keep another rule, see "The check before a write" in [the durable loop](durable-loop.md).

### A folder with uncommitted changes

The engine reads the item folder in the recorded step `gate:tip`, before the gate takes a place in a queue. If the folder has changes that are not committed, the step fails and the run fails with it. No build host waits for such a gate. An ignored file is no change.

- Each refusal of a folder names the folder and the command `beehest resume <item>`. A resume runs the failed step again, so it reads the folder again.
- If you commit a path by hand, push the commit before the resume. The gate judges the new head, a build host clones it from the forge, and the engine pushes only the heads that its own steps made.
- A gate with `at` judges a fresh checkout, and a project with no repository has no commit to compare with. Neither is read here.
- The gate reads the folder again when it starts, because the folder can change while the gate waits, and once more when it ends.
- If the folder has changes at the start, no check runs. The refusal is the recorded result of the gate or of its build job, and a resume runs the gate again.
- If the folder changed while the gate ran and the gate passed, the pass can come from the change. The gate is refused in the same way, and a resume runs it again.
- If the folder changed while the gate ran and the gate did not pass, the gate records that result. Its report also says that the folder changed and names the paths. A refusal here would drop the red result, and a later run could hide it.
- If the folder cannot be read after the gate, a pass is refused and a resume runs the gate again. Any other result stays, and its report holds the error of the read.
- If the program of a gate with `run` ended red and a later call failed, the gate records the red result, and the error ends its report. Such a call is the bank of the work, the release of the host job, the stop of the processes that the program left, or the check of the checkout of `at`.
- A recorded result, green or red, stays. A resume does not run that gate again.

An older build recorded the same refusal, "changed while the gate ran", for a green gate and for a red one. That record does not say which, so a resume keeps the refusal. To test the folder again, make it clean, then fork the run from that gate with `beehest fork <run id> --from <step>`. `beehest status <item>` shows the run id and the step. A fork refuses a run of another build, so first move the run with `beehest resume <item> --on-this-build`. It fails with the same refusal, and then the fork works.

If a run is canceled after its gate recorded a refusal and before the run read it, the first resume can give the old refusal once more. The next resume runs the gate.

The engine deletes no file and commits none. The review loop of the remediation example (`review_fix.star`) sends an agent back with the paths before it starts a gate; see "The `uncommitted` output" in [the durable loop](durable-loop.md).

### Queues

The exclusive queue runs one gate or merge for each project.

A gate on a build host also runs its build job as a child run on the slot queue of the class `gate`, named `slots:gate:<count>`, under the key `host:` and the host name. The count is `host.gate_slots`, with the default 1. A gate on this machine does the same under `host:local` when the project has a `host` block for `"local"`, and takes no slot when it has none. Each key runs at most that many jobs at once. So the gates of all projects on one host share its gate slots, and the gates of two hosts run together.

- The gate keeps its slot in the exclusive queue while the job waits, so a merge of the project still waits for the gate.
- The queues cannot deadlock. A job queues nothing, so no job on the slot queue waits for a slot of the exclusive queue.
- A cancel of a gate, by a newer head or with its item, cancels the build job too. DBOS cancels each level of runs before it lists the children of that level. A child start checks in its own transaction that its parent still has an owner, and the cancel clears that owner. So a job that starts during the cancel is listed and canceled, or its start is refused. The wait of the gate never cancels the job by its id, so a stop that ends late cannot cancel a job that a resume reopened.
- A run that loses its claim on the item cancels its gates in the same way, in the queue and while they run. A run that loses its claim keeps a held gate held. So does a `beehest cancel` with a `beehest resume` after it: only `beehest gate release` releases the gate.
- A program gate that runs on a build host stops its job at a cancel, as a project gate does.
- DBOS commits each level of a cancel in its own transaction. A cancel that fails after the gate level leaves the gate canceled and its job running. The gate of a later head lists a canceled old gate whose job is still queued or running, and cancels it again with its children. `beehest cancel` of the item does the same. A cancel of a canceled run lists the open runs under it first. If there are none, it says the run has nothing to cancel and exits non-zero. Otherwise it cancels them and names them on stderr.
- The exclusive queue still keeps one gate for each project. With `gate_slots` above 1, the gates of different projects on one host run together, and two gates of one project never do.
- The place of a gate in a queue is set when the gate is queued. `beehest gate priority <item> <level>` changes it for a gate that waits. The level is P0, P1, P2 or P3. The command sets the place of the gate on the queue of its project and of its build job on the slot queue of its host. A gate that leaves the queue of its project queues its job with the place that the store holds then, so a raise made while the gate waited reaches the job. The command refuses an item with no open gate and a gate that runs. The workflow library has no call that changes the place of a queued run, so the command writes the `priority` column of the run in the store, and only for a run in the status `ENQUEUED`.
- `beehest gate hold <item>` parks a running gate and stops its build job on a host. The command moves the gate to the queue `gate_held`, which no engine serves, and then cancels the job. The tick of the engine stops the job through the stop path of a cancel. The job frees its slot on the host when its program has stopped, so the next job does not run beside it. If the cancel fails, or the program does not stop in time, the job frees its slot and the program can still run on the host. That time is `host.stop_limit` for a job on a build host. If the program still runs in the engine after five minutes, the next job that would take its slot ends with an error that names the job to stop. On an `ssh`, `slurm` or `skypilot` host the next job does not end with that error: the lock on the host keeps the place until the program ends, so the next job waits, and it starts by itself. `host.max_run` ends a job that still waits. On an `ssh` host, `beehest status` names the job that has the place, and gives the command that frees it when that job was canceled (see [Build hosts](hosts.md)). The gate leaves the queue of its project, so another gate of the same project starts. The run that waits for the gate stays open: the gate is queued, not canceled, so the run does not end as superseded. A canceled gate cancels its job too, and that is a stop: the run that waits for it ends as superseded. The park clears the owner of the gate row, so the old run of the gate cannot record its wait for the canceled job, and it ends. The store drops the end of that run.
- `beehest gate release <item>` moves the held gate to the queue of its project. If the run of the gate lost its claim, run `beehest resume <item>` before the release: a release alone starts the job of the gate on the host, and no run waits for its result. The row of the gate keeps its place, its priority and the time of its first queue, so the gate starts before the gates that were queued after it. The new run of the gate replays its recorded steps, finds its canceled job, and reopens the job on the slot queue. The job keeps its place too. It then starts a new job on the host, see "Recorded steps". The reopen is two recorded steps of the run, and only a run that records its wait for the job as canceled takes them. The first step cuts the earlier run of the job on this engine and waits for it to end, for at most five minutes. A program that does not stop in that time fails the gate and the job stays canceled. The error tells the user to stop the program of the job, and names `beehest resume` for the item. The resume runs the gate again from the stop of the job. A pass of a round does not resume, so its error names `beehest cancel` for the pass and `beehest run` for the round. The second step rewinds the job after its last recorded step, so the job keeps its record, its queue and its slot, and gets the build of the run. A move leaves the job of a held gate on the old build, and only a rewind changes the build of a run. DBOS runs a rewind inside a run in one transaction with the record of the step, and the record checks that the run still owns the gate row. A cancel and a hold clear that owner, and a release gives the row to a new run, so the step of a canceled, held or replaced run is refused and opens no job. DBOS refuses the rewind of a job that is open. Then a third step records whether the job is open on the build of the run: if it is, the run waits for it, and if not, the gate fails. A replay after a restart finds the steps recorded and does not reopen the job again. A move rewinds a canceled gate from its first failed step, which is the recorded wait for the canceled job, so the gate waits for the job that the move reopened and does not reopen it a second time. A move of the item keeps a held gate held: the gate goes back to the queue `gate_held` and its job stays canceled. A restart of the engine keeps the hold, because the hold is the queue name of the gate in the store, and the place of the project stays free. Both commands refuse an item with no open gate. `hold` refuses a gate that waits, a gate that is held, and a gate that runs on this machine. `release` refuses a gate that is not held.
- When the engine starts, each gate and each build job of a gate that waits in a queue gets its place again from the current rules (severity of its item, and a person who waits on its pull request). This runs before the queues start. A gate that runs keeps its place. A place that a person set with `beehest gate priority` stays: the command marks the run in the store, and the start skips a marked run and the build job under a marked gate. `beehest resume` and a queued phase or item run do not get a new place. The place is one write for both commands, because the workflow library keeps the place of a queued run and has no call to change it.
- The class `gate` is reserved. `host.slots` cannot name it, and a `command` call cannot use it.
- Two projects that declare one host must give the same `gate_slots`. The config load refuses different counts, and the refusal names the class `gate` and both counts.

The host of a gate is the cluster that `host_up` recorded. A project that declares one host, or a run that called `host_up`, keeps that host. The engine reads it once, when the gate is queued, and keeps it and the count in the input of the gate. So a replay uses the same host after the project file changes, and a reopened job goes back to the queue of its count.

A project that declares more than one host in `build_host`, with a run that called no `host_up`, places the gate on a host when the gate leaves the exclusive queue, in the recorded step `gate:place`. The step reads each declared host that takes gates, all at the same time. An `ssh` host has 10 seconds to answer. A `slurm` or `skypilot` host has no such limit, because the read of its state can need longer. It drops each host that is not up, is draining or is under `disk_floor_gb`, and a host that cannot be read. Among the others, the first difference decides:

1. A host that no job has alone, and for which no job waits to have it alone.
2. A host that is not over its own `target_load` or `max_memory_pressure`. A key that is not set is no limit.
3. The host with the most free gate slots. A negative number is a backlog, so when every host is full the shortest backlog wins.
4. The host with the lowest load average per core. A host with no load reading comes after the hosts with one: a `slurm` or `skypilot` host gives none.
5. The host declared first.

Rows 1 and 2 count as one test. If every host fails it, rows 3 to 5 decide among them.

The free gate slots are the count of `gate_slots` minus the taken slots. The taken slots are the larger of two numbers: the build jobs of this engine that wait or run on the host, and the gate slots that the reading shows as held. So a slot that another engine holds is not free.

A host with `gate_slots = 0` gets no gate. If the config sets it to 0 while a gate waits for its placement, the engine that starts next skips that host for the gate and logs a warning. If no host is ready, the gate goes to the first declared host that takes gates. A program gate, a gate on this machine and a gate of a project with one host are not placed. A replay reads the record and asks no host, so a restart or a change of the project file never moves a gate. Each placement writes one log line. When a host is ready, the line names the chosen host with its free slots and load, each other ready host with the same figures, and each host that was left out with the reason. When no host is ready, the line names each host that was left out with the reason, and no figures.

A lock covers the read of the free slots and the queueing of the job, so two gates never see the same free slot. One engine owns one state folder, and on Postgres one database, so the lock does not reach a second engine with another state folder and another database: two such engines can choose one host at the same moment. The slot locks on the host still hold the count, so one of the two gates waits there. A gate that queued on a host stays there, even if another host frees first.

The key of a gate holds the list of declared hosts and not the host that ran it, so a pass of one tree on one declared host stands for the same tree on another. When the `host` block has `limits`, the key holds the block of each host in the order of the list, so the key is the same on every host, and a change of one limit gives a new key. Every host in one list must match in architecture and toolchain.

Each job works in its own folder on the host, `beehest-gate-<project>-<head>-<digest of the job key>` under the work root. The job deletes the folder when it ends, and the next job deletes the folder of a job that was killed. Each delete takes the clone first and the marker of the folder after it. A job that a call outside a run starts has no key, so it gets a random digest. Two jobs never share a folder, also when both judge one head at the same time. The job id that the host returns holds that folder. When the job ends, the wait banks the work in that folder only, so the bank of one job never reads the clone of another job. A job with no folder banks the work root, except the folders of jobs that run (see [hosts.md](hosts.md), Repository scan).

A gate on a build host checks for a pass to reuse in the step `gate:reuse` before it takes its place on the slot queue. The pass is a green `beehest/gate` status on the head, posted by the writer role of the project, whose description ends with the digest of the gate key. The check reads no run record. So a gate that needs no build never waits for a host.

### Recorded steps

A project gate of a `gate` step is two recorded steps in the exclusive run:

- `gate:job` reuses a green `beehest/gate` status of the head with the same key digest, or submits the host job and records its id.
- `gate` waits for that job.

When the wait of `gate` ends as `lost`, the steps `gate:lost-start` and `gate:lost-look.<k>`, with a durable sleep between two looks, wait for a proof that the job can no longer run. A proof gives a void gate with the fields `host_loss` and `host_losses`, and the item run records the loss as the step `<call>/host-loss`. See "The wait for a proof" in [hosts.md](hosts.md). When no proof comes within `host.lost_job_wait`, the item run asks the owner, and the step `<call>/lost-ask.<n>` reads the proof after each answer. See "The owner wait for a lost job" in [hosts.md](hosts.md).

The workflow library cannot record from inside a step, so the id needs a step of its own. After a crash between the two steps, the replay finds the id on record and the wait reads the same job: the host gets one job. After a crash or a stop inside `gate:job`, the replay submits again with the same key. The key holds the run id, the step id, the head and the digest of the gate key. The host returns the job that it holds for the key and starts no second one.

A cancel, a hold and the loss of the claim stop the job on the host. When the gate goes on after a resume or a release, `gate` finds that the job on record was canceled. It records that, and the gate takes `gate:job` and `gate` once more. The new step id gives a new key, so the host starts a new job. The state canceled is final, so the old job has ended before the new one starts. If someone cancels the job on the host while its gate waits for it, the gate fails and starts no second job. The next resume starts one.

- If the gate command, the pins, the host or the base commit changed before the replay, the key differs and the replay starts a second job. The first job runs until it ends or reaches `host.max_run`.
- A gate with no digest, for example because its pin file cannot be read, finds its job again only from the same folder and with the same command. A gate at the commit of a pull request runs in a temporary folder, so without a digest it starts a new job.

### A stop of the engine

A stop of the engine leaves the job on the build host, as a crash does. The next engine waits for the same job and reads its result. If the gate command changed in the config, the run keeps the job and the plan on record, and the verdict counts for the old command only. Only these stop the job: a cancel of the run, the loss of the claim of the run, a newer head, `beehest gate hold`, and the limits of the host.

- The wait stops the job only when its context ends with the cause `ErrCanceled`. The tick of the engine gives that cause, and so does the last look at the canceled runs when the engine stops. The stop itself gives none.
- A gate that ends while its engine stops records no verdict from a log that was cut off. The next engine reads the log again.
- If you cancel a run while no engine runs, nothing stops its job. The job runs until it ends or reaches `host.max_run`. A new run of the item gets a job of its own and never reads the result of the old job. A workflow can refuse an item that has an open draft, as the intake of `examples/remediation` does. In that case, mark the draft ready for review before you start the new run.
- A gate on this machine is a process of the engine, so it ends with the engine and runs again.

The batch library gates each union with this `gate` call, so it has the same two steps. After a lost job with a proof, `batch_merge` gates the same union once more, and a second loss in one call ends the call. See "The batch library" in [workflow-files.md](workflow-files.md). A gate call that names a program is one step, `gate`.

### Gate steps

A project sets either `gate` (one command line) or `gate_steps` (a dict of step names to command lines). The config refuses both together. A name is letters, digits, dot, underscore and hyphen, and holds at most 64 characters. A list holds at most 96 steps. The names `head-gate` and `gate-program` are the marker names that the engine writes for itself, and the list refuses them. No other name belongs to the engine.

A rule that a command can decide is a step of the project, a script in the project. It becomes engine code only if a workflow that is not code remediation needs it, and no existing tool owns it. A step that writes to the forge is a builtin, because a command step gets no forge token. Only judgment goes in a prompt.

With `gate_steps`, the gate runs each command in the dict order and gives one result for each name. So a recipe that exits 0 without its work cannot hide behind another step.

- A failed step does not stop the later steps.
- A signal or the time limit of the whole gate (`host.max_run` on a build host) stops the later steps and makes every step `unknown`.
- A step can have its own `timeout`. Write the value as a dict: `"build": {"command": "make build", "timeout": "10m"}`. The `timeout` is a duration of at least one second. A step that runs past its `timeout` is killed and is `unknown` with the reason "timeout" in the report. The later steps still run. The limit of the whole gate stays the outer bound.
- On a build host, `timeout` ends the step with exit status 124. A step that ignores the TERM signal gets a KILL signal 3 seconds later and ends with exit status 137. For a step that has a `timeout`, a marker line with `rc=124` or `rc=137` reads as a timeout. A step with no `timeout` that exits 124 or 137 on its own is a failure.
- After `timeout` kills a step, the wrap sends KILL to the process group of the step, so no child of the step survives, whichever `timeout` the host has. The wrap sends KILL again while the group still takes it, because one KILL on macOS can miss a program that starts at that moment. A child that starts its own session is outside that group: only the cgroup of the job stops it. If the run limit of the host stops the wrap of a step, the wrap sends TERM to that group and then KILL. The step keeps the stdin of the job.
- A step that has a `timeout` gets the default handling of INT and QUIT, as a step without one does. GNU `env` sets it. On a host whose `env` cannot, such as macOS, perl sets it. The job first lets perl start a test command, for at most 5 seconds. The test command reads a number from its stdin and ends with that number as its status. If the status is wrong or the time runs out, the step starts without perl and can ignore INT and QUIT. The check then ends each process that perl left in its process group. `PERL5OPT` and `PERL5LIB` do not apply to this perl, because they can change what it runs. The step still gets them.
- The gate key holds the `timeout` of a step only when the step has one, so a gate list with no timeouts keeps its key.

A job on a build host runs each command in the same way and writes the line `beehest-gate-step <name> rc=<code>` after it. The gate reads these lines from the log of the job. A job that succeeded passes every step, and its lines give only the output and the test counts of each step. A job that failed takes each result from them:

- A step with no line is `unknown`.
- A step line that the log holds twice makes the step `unknown`.
- A step line that ends with ` cut` says that the start of the output of the step is missing.
- A host that cannot give the log gives every step `unknown`, never a pass.

The report of a red gate list holds the output of each failed step, under its name and its exit code, wherever the step stands in the log. This holds for a gate on this machine and for a gate on a build host. The failed steps share the limit of the report, and a short output leaves its room to the longer ones. When the limit cuts an output, its first line says so. The report of a job also names the steps that gave no result, and it gives the end of the log when a failed step has no output. A gate with one command on this machine, and a log whose step lines name no failed step, give the end of the output.

The record of a green gate holds what each step printed, and its report holds the same outputs under the names of the steps, on this machine and on a build host. On a build host, both come from the end of the job log, so an early step can have no output. A host that cannot give the log leaves both empty, and the gate stays green.

The step commands also write to the log, so a step line is a reading and not proof.

The gate key holds the gate list. A gate that passes posts `beehest/gate` on its head with the digest of the key, so a changed gate list, command, test report, build host or pin never reuses an earlier status. A status with no digest, from an older engine, is never reused.

The facts of a project with `gate_steps` show the list in `gate`, as `name: command` joined by `; `, and the names in `gate_steps`.

### The recorded plan

The gate fixes its plan once, in the step that submits the host job (`gate:job`). The plan is the gate string, the list and the report glob of the gate string as they are then. That step records the plan with the job. The wait and the finish judge the job by the recorded plan, never by the config of the day. So a restart after a config edit cannot report a step that the job never ran.

A gate call records the names of that plan in the result field `required`: the names of `gate_steps`. A project with a gate string has no list, and the field is empty.

A merge call refuses a `steps` value that has no result for any name in the `required` field of the gate call that gave it. The merge reads the record, never the config of the day. So a config edit or a restart between the gate and the merge changes neither the check nor a replay.

A program gate (`gate(run = ...)`) gives only the step `command`. So it cannot merge in a project with `gate_steps`.

### Test reports

A gate that exits 0 has not proved that tests ran. A report is a glob, relative to the work tree, for JUnit XML files. A project with a gate string sets it in the key `test_report`. A project with `gate_steps` sets it in the step key `report` of the step that runs the tests, and the config refuses `test_report` next to `gate_steps`.

Every project that has a gate must set a report, with or without a repository and on any build host. The config refuses a gate string without `test_report`, and a list in which no step sets `report`, because the gate would have no test count.

The beehest repository itself writes its JUnit files with `make test`, through gotestsum, into the folder `reports/` (git ignores it), and next to each JUnit file a `go test -json` file `reports/json-*.json`, and the list of those json files in `reports/json-runs.txt`. A project config for beehest sets the `report` of its test step to `reports/*.xml`.

A step with a `report` gets the report check before and after its command, and the check is part of its exit code. A gate string is the one step `command`, with `test_report` as its `report`.

#### On a build host

A gate on a build host cannot read the report files here. So its job command first refuses a report file that the repository tracks. It ends with a check that the glob matches at least one `testcase` element. The job writes a marker line before it fails, and the gate reads the end of the job log:

- A step that passed its command and found no test case fails, and its output says so.
- A tracked report file fails the step, and its output names the file.
- A step that exits non-zero fails with its own exit code.
- A step with no marker line is `unknown`.

#### On a local gate

If a local gate exits 0, the gate reads every file that matches. It sums the `tests` count of every `testsuite` element at any depth, with or without a `testsuites` root. It never reads a `testsuites` test total, so a total and its suites are not counted twice.

The gate also counts failed tests:

- For a suite: the count of `testcase` elements with a `failure` or `error` element, or the `failures` and `errors` attributes of the suite, whichever is higher.
- For a `testsuites` root: the higher of its own `failures` and `errors` and the count of its suites.

| Report | Result |
|---|---|
| One failed test (even with 0 tests) | The step with the `report` and the gate fail |
| No matching file, a file that does not parse, or a sum of 0 and no failed test | The step is `unknown`, and its output names the cause (`ErrNoTests`) |

#### Stale reports

Before the gate command starts, beehest records the modification time and the size of each matching file. After the gate, a file counts only if it was not in that record, or its modification time or size differs. An unchanged file is stale. beehest deletes no file.

beehest reads no clock. So a file with a future timestamp, a coarse timestamp or a clock that steps back does not change the result. If no file counts, the gate fails with a reason that says the gate wrote no new report.

### The candidate gate

A `gate` call with `base` submits the job of a candidate head. A `gate` call without `base` is a sync head or a landing gate: it runs the steps of the project only, with no base commit. A candidate gate never reuses a status, because a status does not record the base commit. With `lane_check_first`, the review loop keeps the result of a gate that passed for a later candidate with the same head and a clean folder (see [durable-loop.md](durable-loop.md)).

The job of a candidate runs its steps apart, each in its own subshell, and a failed step never stops a later one. Each step writes the line `beehest-gate-step <name> rc=<code>`. Each step gets the variables `BEEHEST_BASE_SHA` (the base commit that the engine read for the gate) and `BEEHEST_BASE` (the name of the base branch). Both are empty for a sync head and a landing gate. The job writes one more marker line for itself: `head-gate` (the verdict of the steps). The engine runs no secret scan: a project that wants one lists a step for it (see the secret scan below). The job exits with a failure when a step failed, or when the final check of the gate program failed.

The output of each step goes to a file while the step runs. When the step ends, and before the next step starts, the job shell keeps the exit code, the last bytes of the output and the word ` cut` for a longer output in three of its own variables. A step runs as a child process, and a child cannot set a variable of its parent, so a later step cannot change the code or the output of an earlier one. The job writes these variables after the line `beehest-gate-outputs`, each output with the marker line of its step, and reads no file there.

A step keeps the last `(16384 - 256) / <step count> - 96` bytes of its output. The 256 bytes hold the lines of the job that belong to no step. The 96 bytes of each step hold its marker line with a name of 64 characters, a code of three digits, the word ` cut` and two line ends. A name holds at most 64 characters, and a list holds at most 96 steps, so every step keeps its code and its output inside the last 16384 bytes of the log that a host adapter reads. At 96 steps a step keeps 72 bytes; a single step keeps 16032. The result of `gate` holds the step name, `rc` and `output` for each step. A cut output starts with no part of a token, and the engine removes the secrets of the run that it recognizes: see [the output of a gate](durable-loop.md#beehest-status-run-id-or-item---follow-the-output-of-the-agents).

### The new-tests check

The engine has no step for new tests. A project that wants the check adds two steps that call the scripts of the project:

- `scripts/junit-names.sh <dir or file>...` prints `class TAB name TAB state` for each test case of the `.xml` files under its arguments, sorted, one line for each class and name. The state is `pass`, `fail` or `skipped`. A test case that the files hold with two states takes the worst: `fail`, then `skipped`.
- `scripts/json-complete.sh [--build-failed] <list>` reads a list of `go test -json` files, one path on each line, and judges each file alone. It exits 0 when, in each file, each package that has test files has its final `PASS` or `FAIL` line. Else it exits 1 and prints each bad file and why. A listed file that does not exist is a bad file. With `--build-failed`, a package whose build failed (its `fail` event carries `FailedBuild`) counts as run to its end.
- `scripts/gate-new-tests.sh` runs in the clone after the step that runs the suite. Its inputs are `BEEHEST_BASE_SHA` and the variables `NEW_TESTS_COMMAND`, `NEW_TESTS_REPORT`, `NEW_TESTS_PATHS` and `NEW_TESTS_CACHE`, which the command line of the step sets, with one of `NEW_TESTS_RUNS` and `NEW_TESTS_COMPLETE` and the optional `NEW_TESTS_EXEMPT`. The step works for any runner that writes a JUnit report: the project names its suite command and the globs of its test files, and the engine reads no test name.
- `NEW_TESTS_RUNS` is for a Go suite. It is a file, relative to the clone, such as `reports/json-runs.txt`. The command must write the JUnit files, and a `go test -json` file for each run that it starts (for example with `gotestsum --junitfile ... --jsonfile ...`). It must list those json files in `NEW_TESTS_RUNS`, one path on each line, before its first run starts. `make test` does this from the variables that name its runs, so a slice of `make test` (`GO_TEST_SLICE`) lists only its own runs.
- `NEW_TESTS_COMPLETE` is for any other runner. It is a command that the step runs in the folder of a run, and that exits 0 when the run reached its end. For pytest it is `test -s reports/junit.xml`, because pytest writes the report at the end of the session, so a run that died leaves no report. The step runs the command for the base suite and for the revert run. Set exactly one of `NEW_TESTS_RUNS` and `NEW_TESTS_COMPLETE`. If neither or both are set, the step gives one `error` line that names both variables, and runs no suite.
- `NEW_TESTS_EXEMPT` is a list of globs, split by spaces, in the dialect of `NEW_TESTS_PATHS`. A glob has git pathspec glob rules: `*` does not cross a `/`, and `**` does. If the head changes at least one path against the merge base, and every changed path matches a glob, the step prints `skip the head changes only exempt paths, so it needs no new test`, runs no suite, and exits 0. Use it for documentation and changelog items, which have no test to write. List no glob that matches text the program reads (a prompt or a rule file that `go:embed` or a loader takes in), because a change to that text changes behaviour. A head with one path outside the globs and no new test is refused. A refactor with no new test is refused too.

The project lists `scripts/` in `gate_program`, so a head cannot change the scripts that judge it. A project that is not beehest copies `gate-new-tests.sh`, `junit-names.sh` and `json-complete.sh` into its own `scripts/` folder, lists that folder in `gate_program`, and lists the step in its project file. `examples/config/projects/beehest.star` is the example for a Go project, and `examples/config/projects/example.star` shows a pytest project. The completeness command in `NEW_TESTS_COMPLETE` is part of the cache key.

The script finds the merge base of the head and the base commit. It runs the suite on the merge base once for each merge base, suite command, report glob and reader, and keeps the parsed base report under those four, in the folder `NEW_TESTS_CACHE` outside the clone. A suite that fails on the merge base still gives its report, and a test that is red on the base is not new. The script does not read the exit code of the suite, because `make` gives 2 and `go test` gives 1 for a panic, for `os.Exit` and for a kill. It reads the `go test -json` files that the list `NEW_TESTS_RUNS` names (`gotestsum --jsonfile` writes them), and judges each file alone. A suite ran to its end when, in each listed file, each package that has test files has its final line: the output event that names no test and whose text is exactly `PASS` or `FAIL`. The `testing` package prints that line when the tests of the package end. A failing test does not stop it. A panic, `os.Exit`, a kill of the test binary, a test timeout and a kill of `go test` or `make` do not print it. A package that does not build has no such line. A package that has no test files is ignored. If the list is empty, a listed file does not exist, or a package has no final line, the suite did not run to its end. A crash in the last test counts as a crash. Each file is judged alone because `make test` runs one package in several shards, each with its own json file: one finished shard must not hide a crashed shard, and a shard that never wrote its file is a crash. For the base run the script gives the line `error` with the merge base, each bad file and why, and keeps nothing, so the next gate runs the base suite again. `scripts/json-complete.sh` applies the rule, and its text and the path of the list are part of the cache key. The revert run follows the same rule: a crash there gives the line `error` and the step exits 1, because the test that the crash cut off is not in the revert report and looks like a pass. A report that cannot be used (no file, no test case, a tab in a name) gives the line `error`, and nothing is kept. It writes each file under a temporary name and renames it, so no reader sees a partial file. It compares the head report with the base report per test, by `classname` and `name`. A subtest is its own test. The script prints:

- `new <class> <name>` for each new test,
- `failed <state> <class> <name>` for each new test that failed or was skipped on the head,
- `base-pass <class> <name>` for each new test that passed or was skipped on the merge base,
- `not-run <class> <name>` for each new test that has no case in the report of the revert run, because its build or its import failed on the merge base,
- the end line `end new=<n> failed=<n> base_pass=<n> not_run=<n>`, or one line `error <reason>`, or the line `skip <reason>` when there is no base commit or the head changes only exempt paths.

Each kind of line stops at 50 lines. The end line carries the full counts. The step exits 0 only when the head has at least one new test, none failed on the head, and none passed on the merge base. A `not-run` test is red: a test of new code does not build or import on the merge base. It proves less than a failed assertion, so the reviewer reads the output of the revert run. With no base commit the step exits 0 and runs no suite. A failed step fails the gate.

### A merge base older than the check

The step runs the suite of the merge base with the command of the merge base. A merge base from before this check writes no list of its runs. The step then gives `error the suite of the merge base <sha> wrote no list of its runs in <NEW_TESTS_RUNS>. The merge base is older than the check. Rebase the branch onto <base commit>`, and keeps nothing. The step has no fallback. The exit code, the JUnit report and a glob of the json files each read a crashed run as finished, and a skipped check gives no sound. A branch rebases once after the check lands.

### A limit of the check

A `TestMain` that prints a line that is exactly `PASS` or `FAIL` itself, and then exits, is read as finished. Its line looks like the line of the `testing` package. A test pins this limit by name, so a later change is deliberate. For such a package the terminal event is `fail` while the line says `PASS`, so a comparison of the two would close the gap. It is not adopted, because a race detector exit (status 66 after a `PASS` line) and real suites are not measured.

### The revert run

A new test must fail without the change. The step checks this on the merge base: it checks the merge base out in its own folder, copies onto it the test files that the head added or changed (the globs of `NEW_TESTS_PATHS`, for a Go project `**/*_test.go **/testdata/**`), and runs `NEW_TESTS_COMMAND` there. It reads the reports of its own folder only, never the reports of the head. A new test with a failed case in that report is red. A new test with a case that passed or was skipped is `base-pass`, and the step refuses the head. A new test with no case in that report did not build or did not import on the merge base. It is red too, and the step names it `not-run`. The revert run must run to its end (see above); else the step gives `error`. The one allowance is for Go: the revert run takes a package whose build failed as ended (`json-complete.sh --build-failed`), because the test of a new function does not build without it. The base suite keeps the strict rule, so a merge base that does not build is still an `error`. A runner that judges its runs with `NEW_TESTS_COMPLETE` needs no allowance: pytest writes its report after a collection error. The revert run runs again for each gate; only the base suite is cached. The `before_review` function of `review_fix.star` (see `workflow-files.md`) gives, for each step that did not pass, one finding with its name and exit code, and the lines of its output, such as each `base-pass` line.

### The secret scan

The engine has no secret scan and names no scanner. A project that wants one lists a step, for example `"secret-scan": {"command": "sh scripts/secret-scan.sh", "timeout": "5m"}`. A project that lists none runs no scan.

`scripts/secret-scan.sh` is the step of beehest, and `examples/config/projects/beehest.star` is the project file of beehest that lists it. It reads `BEEHEST_BASE_SHA`. With an empty value (a sync head, a landing gate or a local gate) it exits 0 and runs no scanner. With a base commit that shares no history with the head it exits 1. Else it runs `gitleaks git` over `--diff-merges=separate --text <merge base>..HEAD`, which reads the commits that the head adds to the base. `--text` makes git show every file as text, so a `.gitattributes` file of the head, in any folder, cannot mark a file binary and hide a key, and a NUL byte beside a key cannot hide it either. gitleaks runs with an empty folder as its source, `GIT_DIR` set to the repository, an empty `--gitleaks-ignore-path` and `--ignore-gitleaks-allow`, so a `.gitleaksignore`, a `.gitleaks.toml` or a `gitleaks:allow` comment of the head cannot allow a key. The scan uses the default rules of gitleaks. `--diff-merges=separate` gives a merge commit one patch for each parent. A finding fails the step only when the patch against every parent holds it, as in the name scan. A key that only the resolution of a merge adds is in every patch, so it fails the step. A key that only one side of a merge holds, for example a key that the base already holds when the head merges the base into itself, is in the patch against the other parent only, so it does not fail the step. gitleaks gives two matches inside one decoded base64 or hex token the same line and the same column, so a repeat of a record does not show a parent. The step counts parents instead. Its one gitleaks call is a shell function, and it runs the function twice when the first report holds a finding and the range holds a merge: the second run reads the patch against the first parent alone (`--merges --diff-merges=first-parent`), with the same flags as the first. For a commit with N parents the step keeps a record only when the first-parent run holds it and the other parents hold it at least N-1 times in all. That is exact for two parents. For three or more parents it never drops a record that every patch holds, and it can refuse a record with two or more matches that only some parents hold. A line with two matches is one finding. The step fails closed: it exits 1 when `git rev-list --merges` fails, with the code of gitleaks when the second run fails, with exit 1 when the second run writes no report file (gitleaks always writes one), and with exit 1 when the second report holds a record that the first report lacks. An empty second report is normal when the base is the first parent. The step prints the rule, the file, the line and the commit of each finding, and never the matched text. It exits 1 for a finding, and with the code of gitleaks when gitleaks itself fails. A failed scan fails the step, so it fails the gate.

The project lists `scripts/` in `gate_program`, so a head cannot change the script. The project also lists `.go-test-coverage.yml`, the coverage config of `make check`, because the default table of the gate program has no entry for `go-test-coverage`. It lists `.gitleaks.json`, `.gitleaks.toml` and `.gitleaksignore`, the files that gitleaks reads. The secret scan gives gitleaks an empty source folder, so it reads none of these files; they guard other uses of gitleaks. When `.gitleaks.toml` is there, gitleaks reads the first `.gitleaks.<ext>` in the extension order of viper v1.19.0, and `json` is the only extension before `toml`.

The version of gitleaks is `GITLEAKS_VERSION` in the `Makefile`. `make setup` and the CI `test` job install it. A test with a planted key proves that the script fails. The test builds the key from parts at run time, and it fails when `CI` is set and gitleaks is missing.

### The name scan

The engine has no step for private names. The remediation example keeps them out of issues, comments, commit messages and pull requests with `vars.private_names` (see [workflow-files.md](workflow-files.md)); this step reads the diff. A project that must keep names out of a public repository (the names of storage buckets, of clients, of datasets) adds one step that calls `scripts/name-scan.sh <list>`, for example `"name-scan": {"command": "sh scripts/name-scan.sh /home/jobs/private/names.txt", "timeout": "5m"}`. The step holds no name. The list is a text file on the build host, outside every clone, and the project file holds only its path. The step refuses a list that lies inside the work tree.

The list has one name on each line. Blank lines and lines that start with `#` are skipped, and a CR at a line end is removed. A name is text, not a pattern. The step refuses a name of fewer than 4 bytes, because it matches almost every diff, and names the line of the list, never its text.

At each run the step writes a gitleaks config in a temporary folder, with one content rule and one path rule for each name, and removes the folder when it ends. It scans every commit of `<merge base>..HEAD`: the added lines and the file paths. A name that a later commit removes is still refused, because the commit is pushed. A name that only the base holds is not scanned. The step does not read commit messages. gitleaks decodes base64 text by default, so a name inside a base64 token is also refused. The step asks for no other decoding. The step passes `--config`, an empty folder for `--gitleaks-ignore-path`, and `--ignore-gitleaks-allow`, so a `.gitleaks.toml`, a `.gitleaksignore` or a `gitleaks:allow` comment of the head cannot allow a name. It passes `--text` in the git options, so a NUL byte, `-diff` or `binary` in a `.gitattributes` of the head cannot hide the added bytes. It passes `--no-renames`, so a file that the head renames to a listed path counts as an added file. It passes `--diff-merges=separate`, so a merge commit has one diff against each parent. The step keeps a finding of a merge commit only when the diff against every parent holds it. It counts parents with a second run of its one gitleaks call over the patch against the first parent (`--merges --diff-merges=first-parent`, the same flags and the same config as the first run), because two matches inside one decoded token, and the path findings of two hunks of one file, have the same line and column. The count and the fail-closed rules are those of the secret scan, so a name twice in one token of the base does not count as two parents. A line that one parent already holds is in the diff against the other parent only: the commits of the head scanned it, or the base holds it. So a name that only the resolution of a merge adds is refused, and a name that the base holds is not refused when the head merges the base. The step also passes `--no-textconv`, so a diff driver of the host cannot hide an added line. The head cannot select a driver itself: gitleaks runs git in an empty folder, which has no `.gitattributes`. A file whose path holds a name has its content findings printed with the path withheld, and gitleaks decides that match with the same rule that finds the path. The project lists `scripts/` in `gate_program`, so the head cannot change the script.

The step prints its own lines and never the output of gitleaks. A name in a line gives `name-scan: refused <file>:<line> rule <id>`. A name in a path gives `name-scan: refused a path in commit <12 characters> rule <id> (path withheld)`, because the path holds the name. The last line is `name-scan: <k> finding(s)`. The step exits 0 when the diff is clean, when the list holds no names, and when there is no base commit (a sync head or a landing gate). It exits 1 for a finding, a missing list, a list inside the work tree, a short name, or a head with no shared history with the base. It exits 2 when it has no list argument, and with the code of gitleaks when gitleaks fails (127 when it is absent). A project that lists the step wants the scan, so a missing list fails the step.

### Non-zero exits and kills

- A gate that exits non-zero fails, and the report is not read. The step is `fail` with its exit code, and its report is not read. The later steps still run.
- A local gate that the gate time limit (`host.max_run` of the block for `"local"`, one hour by default) kills, or that a signal kills, has no result. Every step is `unknown`, and the report says what killed the command. The review loop reads it as a void gate.
- A gate command that exits 124 on its own is a failure.
- A local gate that fails while the temporary folder is on a file system of its own that is under `host.disk_floor_gb` has no result (see [hosts](hosts.md), disk floor). A command that exits 0 with a report that holds a failed test fails the gate, so it has no result either.

### Void gates

A gate with no failed step and at least one `unknown` step is void, not red.

- `batch_merge` of the batch library ends the call with "the gate gave no result" and blames no member.
- The review loop of one item starts no fix agent for it. The loop reruns a void gate twice in the same run. Each rerun is a new recorded gate step, because a resume replays a recorded result and never runs a recorded step again.
- After the reruns, the loop asks the owner, and an answer runs the gate again. After three answers it refuses and names the steps with no result.
- The loop of `examples/local` still reads a void gate as red.

Three states, one owner: `internal/gate` sets `pass`, `fail` and `unknown`.

### Gate program

The gate program is the set of repository paths that hold the program of the gate, such as `Makefile`, its shadow files and `scripts/`. The gate takes its program from the base commit and its code from the head. See `configuration.md` for the rules that the config checks.

The config computes the list once, when it loads the project. When the owner key `gate_program` is not empty, the list is that key joined with a default list, sorted, with each name once. The owner list only adds. An empty or unset `gate_program` gives an empty list, and the gate runs as before.

The default is the same for every gate. A non-empty `gate_program` gets all 15 names of the table, whatever `gate` and `gate_steps` say. The config does not read the commands, because a launcher that it does not know (`mise exec`, `nix develop -c`, `uv run`, `docker run`, a gate script that calls `make`) would hide a program from it. Each program reads these files at the root when no option names a file:

| Program | Files | Source |
|---|---|---|
| `make`, `gmake` | `GNUmakefile`, `makefile`, `Makefile` | the GNU make manual, "What Name to Give Your Makefile" |
| `golangci-lint` | `.golangci.` with each of `json`, `toml`, `yaml`, `yml`, `properties`, `props`, `prop`, `hcl`, `tfvars`, `dotenv`, `env`, `ini` | golangci-lint v2.16.0 searches for the name `.golangci`, and viper v1.12.0 tries each extension of its supported list |

The default lists a file even when the gate does not use its tool. A head that adds such a file for a tool that the gate does not run is refused too, and the owner lands it with `beehest gate --own-program`. The owner list only adds, so no entry removes a default name.

The default has limits. A tool that no listed program covers is not in the table: list its files in `gate_program`. For beehest, the key lists `scripts/` and `.go-test-coverage.yml`, because `go-test-coverage` is not in the table. An option that names a file, such as `make -f x` or `golangci-lint -c x`, adds no name: list the file. The default holds no file outside the root, no file above the repository or in the home folder, and no `go.work`.

A gate on a build host with a gate program runs these words, in this order, in a new clone of the head. The clone holds no untracked file, and the job runs no `git submodule update`.

1. Snapshot. Before any head command, the job fetches the base commit into a private bare repository and copies the bytes and the mode of each listed path into a folder of the job. The job also keeps a digest, a mode and a link target for each file in shell variables. The final check reads only these variables, never the folder. Git reads the private repository with no replace refs and no config of the machine. The one exception is the fetch of the base commit from the clone URL when the clone itself lacks it: that fetch reads the config of the machine, which holds the credentials.
2. Refusal. If the head changed a listed path since the merge base with the base commit, the job fails with the line `beehest-gate-program` and the changed paths. The gate result then has the step `gate-program` in the state `fail`.
3. Overlay. The job removes each listed path from the clone and restores it from the snapshot. A path that the base lacks stays absent, so a head cannot add `GNUmakefile`.
4. Final check. After the last head command, the job compares each listed path with the values that the job kept in shell variables, by the digest of the bytes, the execute bit and the kind of file. Head code cannot change a shell variable of the job. The job resolves git, env, find, sort, readlink, cat, the digest tool, tail, od and awk to absolute paths before any head command, so a tool that the head puts first on the PATH is not used. A head that can write a tool at its resolved path, as a head that runs as root can, defeats this check, so run the gate as a user that cannot write the system tools. The check uses no git word, because the head writes the git config. A listed folder can hold a file with any name, also with letters outside ASCII or a new line: git and `find` give each path with NUL at its end, and the job keeps it as octal escapes, so no variable holds a byte of a name. A message shows a new line in a name as `?`. A changed, added or missing file, a link that points elsewhere and a file that is not regular, a link or a folder all fail the job.

The base commit is the one that the engine read once for the gate. A gate with a gate program and no base commit starts no job. The gate key holds the list.

A local gate with a gate program runs the same words. The gate makes a new folder, and the job clones the worktree of the item into it with `git clone --no-local`. The copy holds its own object files, so it shares no file with the worktree, its git folder or the source. The job then removes the `origin` remote, so the git config of the copy holds no path of them. The job reads the base commit from the source of the project when the copy lacks it.

Every git call of a local job goes through one shell function, the clone, the checkout and the report check included. The function starts the git that the engine resolved through `env -i`, so the call gets no variable of the caller except `PATH`, `HOME` and `TMPDIR`: no `GIT_TEMPLATE_DIR`, `GIT_CONFIG_COUNT`, `GIT_CONFIG_PARAMETERS` or other `GIT_` variable. It sets `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`, `XDG_CONFIG_HOME` to an empty folder of the job, `GIT_NO_REPLACE_OBJECTS=1` and `GIT_TERMINAL_PROMPT=0`, and it passes `-c core.hooksPath=/dev/null`. Each repository that the job makes, the copy and the snapshot, takes the empty folder as its template, so it holds no hook. The template is the defense that holds on every git: Apple Git 2.39 still runs a hook of the repository in `git remote remove` with `core.hooksPath` set. So no config file or attributes file of the user or the machine reaches these calls, with the sandbox on or off, and no hook, template hook or `core.fsmonitor` command runs. The fetch of the base commit from the source has no exception here.

This has a cost for a private repository. A local project with no `source` reads the base from the forge. When the copy lacks the base commit, the job fetches it from the forge with no credential helper and no prompt, the fetch fails, and the gate fails closed. A local `source` folder, or a copy that holds the base commit, does not need the fetch. A host job runs its clone and that fetch with the config of the host, because that config holds the credentials of the forge. Its checkout and the other git calls of the gate program run as in a local job.

The engine finds git, env, find, sort, readlink, cat, the digest tool, tail, od and awk once, when it starts, and gives these absolute paths to the job. A tool that an agent step puts first on the PATH after the engine starts is not used by the words of the gate program. A tool that is first on the PATH before the engine starts is used. An agent step of an earlier run can put a fake tool there, and the gate does not see it. Only the sandbox of #438 closes this.

With the sandbox on, the job runs under the enforcer in that folder. The plan lets it read the worktree, its shared git folders and a source that is a local folder. With the sandbox off, head code runs as the user and can write any path that it can name. This includes any tool in a folder that the user can write, and the tools above when they live there, as in `/opt/homebrew/bin`. The gate keeps head code from the paths that it finds in the copy, and no more. A job that fails keeps its log in the report. A job that fails with a log line `beehest-gate-program` gives the step `gate-program` in the state `fail`. The limits of an unsandboxed gate stay: head code can still write the tools of the host, `go.work` and the git config of the copy, and the final check does not see them.

#### The owner command

A pull request that changes a listed path fails the refusal by design. The owner runs `beehest gate --own-program <pull request> [project]` on a terminal. The command refuses to start when its input or output is not a terminal. It prints the diff of the pull request and runs nothing until the owner types the number of the pull request. The printed diff shows each control character except the line break and the tab, each format character (such as a bidi override or a zero-width space) and each line or paragraph separator as an escape such as `<U+202E>`. The command runs the gate of the project with an empty gate program, so the head runs its own program with no overlay and no refusal. Then it posts `beehest/gate` on the head with the description "gate program changed, run by owner command" and the gate key. The status is `success` for a pass and `failure` for a fail. The status goes through the writer role of the project.

The command refuses a pull request on the branch of an item. The engine names the branch of an item for the item, with one rule for the worktree, the branch lookup, the pull request lookup and the pull request it opens. The push step pushes to the branch that the workflow names. The command reads the items from two places: the runs of the project, and the open items that the tracker of the project lists, through the same tracker read as the queue. When the tracker cannot list its items, the command stops before it reads any path. The command takes the head branch without the spaces around it and without a `refs/`, `heads/` or `refs/heads/` prefix, and compares it with each item id, ignoring case. It refuses the branch when the branch is the item id, or starts with the item id and then a character that is not a letter or a digit, such as `bh-12-gate` or `bh-12/x`. It admits a branch that holds the item id elsewhere, such as `fix/bh-12`, and a branch whose prefix only looks like the id, such as `bh-123`.

The command refuses a pull request whose base is not the base branch of the project. A status stands for the commit on every pull request, so a pull request into another branch would bless the commit for the base branch. It also refuses a head that is behind the base branch, so the gate never judges code that the base has since changed. It reads the tip of the base branch once, and the paths, the diff and the ancestor check all use that tip. After the gate, it reads the head of the pull request and the tip again. When either moved, it posts nothing. A move in the short time between that read and the post is not seen; a ruleset that requires an up-to-date branch closes it.

The command refuses a pull request that changes a path that the gate program does not list, and a pull request that changes a submodule. It reads the changed paths with git, against the tip of the base branch. A rename shows as a delete of the old path and an add of the new path, so a rename and a long file list cannot hide a path. A project with no `gate_program` lists no path, so the command refuses every change.

The command is not a barrier. The terminal and the diff stop a script by mistake. An agent step that is not in a sandbox can still push a branch under another name and run the command. Only the sandbox closes that.

### Pinned tools

A gate that passes with the wrong tool proves nothing about the pinned tool. The optional project key `pin_file` names a file in the format of `.tool-versions`: one tool and its exact version on each line. A `#` starts a comment. The path is relative and has no `..`. The config refuses any other path.

beehest reads the file at the base commit (`git show <commit>:<file>`), not in the work tree of the lane. So a lane cannot edit its own pins. The engine reads the base commit once for each gate: the tip of the base branch at the source of the project (`git ls-remote` in the push repository of the project, as the writer of a project with `credentials`, so no setting of the clone config reaches it). The key of the gate reads the tip, and the host job takes that same commit from the key, so a push to the base between the two changes neither. The commit goes into the plan of the gate and into the host job, and every later read of the base uses it, never the branch name. The tip must be a full commit id of 40 hexadecimal digits. If the clone lacks the commit, the engine fetches that commit by its id from the source into the push repository, then into the clone over the file transport. A source that speaks git protocol version 2 serves a commit by its id. A plan that an earlier build stored with a pin file and no base commit is void: run the gate again. A lane can move `origin/<base_branch>` in the clone, and it cannot move the source. A gate call with a `base`, the branch that the head merges into, reads the tip of that branch instead, so a child of a round gates with the pins of its round base. If the engine cannot read the base commit, the gate fails and the error names the base branch. The gate key holds the base commit and the pin text that it read.

A gate call with a `pin_base` reads the file at `origin/<pin_base>` and turns on no candidate check: `base` does both, and `pin_base` only the first. A call with both reads the file at `pin_base` and runs the checks of `base`. The sync gate of a round sets `pin_base` to the round base. The landing gate of a `merge` call reads the file at the `base` of the call, with no candidate check. So a round that changes a pinned tool on its round base gates its sync head and its landing union with the new tools, as its children do.

#### The probe

Before each gate command, in the same shell as the command, a probe asks each tool for its version with `<tool> version`, then `<tool> --version`. It never reads a version from a name on the path.

- A word of the output must equal the exact pinned version, with or without a leading `v` or the tool name. Pin `1.27` does not match `1.27.3`, and pin `1.2` does not match `go1.27.3`.
- The check runs the tool by name in the directory and the environment of the gate. A gate that sets its own PATH or runs the tool through a wrapper is not checked.

The probe is part of the command text, so a gate on a build host runs it on the host. A tool at another version writes the line `beehest-gate-void <tool> <pinned version> <text>` and exits with 97. The gate reads that line from the log of every failed job, whatever else the project sets. A host log that cannot be read leaves a failed gate, not a void one.

#### Void on a pin mismatch

The gate is void when:

- a tool is at another version,
- a tool gives no version, or
- the pin file is absent at the base commit, empty or malformed.

Then the gate command does not run, and every step is `unknown`. The report names the tool, the pinned version and the version found.

The gate key holds the versions that a local tool reports only for a local gate.
