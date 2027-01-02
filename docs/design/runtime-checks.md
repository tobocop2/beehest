# Runtime checks

Part of the [beehest architecture](../architecture.md).

This part covers the lane ledger, the pick of a runner, the machine check (`beehest doctor`), the pull request check before an action, the review poll and the closing issues of a first review. The ledger is a tool of the remediation example. The others are part of the engine.

## Ledger

`ledger` is a tool of the remediation example, in `examples/remediation/tools/ledger`. It is not part of the engine: no file under `internal/` or `cmd/beehest/` names it. The command is `remedy ledger`.

### Storage

`ledger` keeps one row for each lane of each pull request. The rows are a SQLite file in the state folder, with mode 0600. There are two tables:

- One table holds the lanes.
- A second table records the issues that the first review of a key closes.

The time of a row is kept to the minute, in UTC.

`ledger` imports `examples/remediation/tools/check` and the SQLite driver `modernc.org/sqlite`. The print lines of a command line are not here: `Add` returns what it did, and the command prints it.

### Writes

`Add` writes in one `BEGIN IMMEDIATE` transaction. So two writers never lose a row, and a reader sees a whole transaction or none of it.

- An `Add` waits up to 30 seconds for another writer, then refuses with the locked error.
- A read that meets the journal of a crashed writer rolls it back with a read-write connection. In a folder that cannot be written, it refuses.
- `Add` records a lane once. A key that has a row for the lane is left as it is.
- A request with no time is refused.

### Closed issues of the first review

The first review of a key also records the issue numbers that the pull request closes, in the same transaction as the lane row. The numbers come from the `Closing` function of the request. It is read before the transaction starts. The first writer to commit the closes of a key wins.

The closing-keyword pattern spells each letter in both cases, because Go case folding maps the long s to `s`.

### Queries

A fix lane is a fix, a rework or a relay.

- `Rounds` counts the fix and rework rows on one mechanism since the last design row.
- `Since` returns whole days from the latest row of a kind.

### The state folder

The state folder is a flag. Every `remedy ledger` verb takes `--state <folder>`. `remedy admit` takes the same flag. The ledger file is `lane-ledger.db` in that folder. A writer waits in turn on an operating system lock on `lane-ledger.lock` in the same folder, with no time limit, and a reader never takes that lock.

The tool does not guess the folder from the working folder, and it reads no environment variable for it. The workflow passes the folder that it keeps for the run.

### Commands

`remedy ledger add <key> <lane> <kind>` records a lane:

- A fix lane takes `--mechanism`, `--model` and `--round`.
- An `owner-add` row takes the issue number as the lane, and `--words`.
- The first review of a key needs the issues that the pull request closes. `--body-file <path>` takes the closing keywords of a file. `--pr <number>` reads them through the forge of the `origin` remote with the read of the section Closing issues, and only when the ledger asks for it.
- The time of the row is the time of the run.
- The verb prints the issues that a first review recorded.

`remedy ledger count <key> <kinds>`, `rounds <key> <mechanism>`, `prior <key> <lane>` and `closes <key>` print the answer of the ledger.

A refusal of the ledger and a failed read are exit code 2.

## Runner pool

`pool` picks the runner of an agent that has room.

### The pick

A runner has room when each window of its usage is under the cap of that window in the pool of its agent (`config.Pool`). A window with no cap does not limit the runner, and a cap on a window that the usage lacks does nothing. The adaptive limit of the queue `agent-steps` (`agents.concurrency = "adaptive"`) adds one phase only when every runner of the agent kind has room. A runner that reads unknown has no room.

An agent lists its windows from the shortest to the longest. The pick compares the last window first. For Claude the pick order is:

1. the lowest seven-day use,
2. then the lowest five-hour use,
3. then the first runner in config order.

The refusal lists the caps of the agent in the sorted order of the window names.

For an agent that reports usage, a runner whose usage is unknown is never picked.

### Busy logins

The engine gives `Select` the logins that have an agent step running or queued. The pick prefers a runner that is not among them. When every runner with room is busy, the pick is the same as without the list.

The engine reads those logins from the open phases of the `agent-steps` queue and from the open runs that a spawn or the queue started. Those runs hold their login from the start. A run that `beehest run` started holds its login only while one of its phases is open. Between phases its login reads free, and a second step on it waits for the per-login limit.

### No runner has room

When runners exist and none has room, `Select` returns `NoneQualifiesError`. The error holds the earliest reset time that the pool knows, and `ResetAt` returns it. The run does not move to another agent.

The refusal ends with "Wait for it." only when a reset time is known or no runner needs a login.

A reset time prints with its offset and, when it has a fraction, six digits of it (`05:00:00.500000+00:00`).

### The wait for a usage limit

A wait depends on one login: the one that gets room first, and of its windows over the cap the one that resets last. With several logins at one time, it is the first of the config. A call with a fallback waits for the runner of the two that gets room first. The wait names that login by its name in the config, its window, the use, the limit and the time of the reset.

A run that waits on a usage cap does not read the pool again before the reset, so a new runner or a raised cap needs `beehest cancel --run <run id>` and a new run.

The engine log has one line at the start of a wait. A further look that finds the same login, window, limit and reset time writes none, and neither does a restart of the engine: the line comes from the body of a recorded step. A change of the use alone is no new wait.

`beehest status` shows the wait in place of the name of the step: a note in the text, `usage_wait` in the JSON output of the run. `beehest status <run id>` shows `usage_wait` on the line of the step. A call with a fallback records the wait as `<call>/usage-wait` before its sleep.

Each command that starts a round prints one warning for each login that is at or over a limit, or whose usage cannot be read: `beehest run`, `beehest round continue`, `beehest round restart`, `beehest resume` and `beehest fork` of a round. `beehest serve` prints them when it starts, because its engine goes on with each open round. A warning stops nothing. The command has no ledger, so for a runner with a counted window it says that it cannot read the usage.

### The caps and `beehest run`

`beehest run` never refuses a run because of the caps, and it exits with no code for them. The run starts. A run with no agent step never reads the usage. The command itself reads it once at the start of a round, for the warning. `beehest resume` and `beehest fork` of a round, and `beehest serve`, read it once for the same warning.

The first `agent` step that names no `runner` picks the login, as a recorded step named `login#<n>`.

| `Select` result | What the step does |
|---|---|
| `NoneQualifiesError` with a reset time | Sleeps with the durable sleep of DBOS until that time, then picks again as a new recorded step. A reset time in the past waits one minute. |
| `NoneQualifiesError` with no reset time | Fails with the same text as before. `beehest resume` picks again. |

A provider limit that stops a run after the pick is not a new pick. The step waits for the reset that the agent reported and runs again with the same login. See "Provider limits" in `durable-loop.md`.

`beehest run --over-cap` changes only the case where no runner has room. Then the step takes the runner with the lowest use, from `SelectOverCap`, and its record holds `over_cap` true. A runner under the caps is taken as usual. A runner with unknown usage is never taken.

### Reading usage

`pool` reads no usage. It takes a `Reader` function value and reads all runners at the same time, so the whole read takes one timeout. A reader that panics gives an unknown reading and leaves the others.

A `Usage` holds a list of named windows, each with the percent used and the reset time. The profile of the adapter declares the names and the default caps (`Windows`), and the usage of a reading holds those windows only, in that order. The window types `Window`, `Usage` and `Reading` live in `model`, because the reader is a layer 1 package and layer 1 cannot import `pool`. A `Reading` holds usage or a reason. Its zero value is unknown.

### The Claude reader

`agent/claude` has the reader. It starts the CLI with stream-json in the folder `/`, sends one `get_usage` request and stops at its answer. The CLI gets the allowlisted variables and the login of the runner only (`agent.LoginEnv`), never a token. On Linux the CLI starts under the outer layer of a sandboxed Claude step (bubblewrap), which writes the login folder of the runner and the system devices only and keeps the network. If bubblewrap cannot run, the reading is unknown and the CLI does not start. The reason says to install bubblewrap and allow unprivileged user namespaces. As no reading means no pick, a Linux host with no working bubblewrap refuses every Claude runner, also with `sandbox = "off"`. A system with no outer layer, such as macOS, starts the CLI as it is.

The read has three limits:

- 30 seconds from the context,
- 4 MB of output,
- one process group that dies at the end.

The reader maps a reply to a reading as follows:

| Reply | Reading |
|---|---|
| The CLI cannot start, exits without an answer, or the reply has no usable window | Unknown, with the reason |
| A utilization outside 0 to 100 | Unknown |
| A window with the value null | Not open now: 0 percent with no reset time |
| A window that is missing, or is not an object | Unknown |
| A success reply with `rate_limits_available` false | Unknown, and needs a login (see below) |
| A success reply with no `rate_limits` and no such flag | Unknown |
| A reply line that is not valid JSON, such as one with `NaN` | Skipped |

A success reply with `rate_limits_available` false has no Claude plan limits: the profile is not logged in, or it uses an API key. Its reason names the runner and gives the command `CLAUDE_CONFIG_DIR=<dir> claude`, then `/login`.

## Doctor

`beehest doctor` checks that the machine can run beehest. It prints one line for each check: `ok`, or `FAIL` with the fix. A `WARN` line names an effect that stops no run. It exits 1 when any check fails. Before the check of the database and of the tokens, it prints a line `wait` with the name of the check.

### Checks

The checks are a table of a name and a function that returns an error, the fix, or nil. The programs come from the projects:

- `git` always,
- `bd` when a project names beads for the tracker or the claims,
- `gh` when a project names GitHub for the tracker or the forge.

`bd` has a version check, and so has `gh`: `gh` must be 2.94.0 or newer, the first release with every command and flag of `gh` itself that beehest uses. `gh stack` is an extension. A run reads the version of a `gh` on the path at its start too, and refuses an older one there.

`doctor` makes the checks of the start of a run, in the order of a run, and names the same fault first. A line that says `FAIL` for the database, the log file or a token names the fault that stops a run. For `dbos.db` the words differ from the words of the run.

The line `state folder` reads the mode and the owner of the state folder. A folder that is not there passes when a run can make it: the user can write and enter the nearest folder above it that is there. A link to nothing is refused.

`doctor` writes nothing into the state folder or the database, makes no file there, and takes no lock of an engine. It can run beside an engine.

The checks run in this order:

1. The config folder loads.
2. The state folder, then the temporary folder (`TMPDIR`, else `/tmp`), lie outside the `source` folder of every project. A run uses the same list of these two checks.
3. The address in `BEEHEST_DATABASE_URL` parses.
4. The mode and the owner of the state folder.
5. The log file `flow.log` opens for an append. When it is not there, its folder lets a run make it.
6. The database:
   - On Postgres, the server answers within 10 seconds. The check makes no schema and no table.
   - On SQLite, no folder and no symbolic link stands at the name of `ledger.db`, `inbox.db` or `local.db`. The `-wal` and `-shm` names beside them are files or are not there, and so are the names beside `dbos.db`. `dbos.db` opens for a write.
   - The check does not read what the database holds, and does not check the rights of the database role.
7. `git`, `bd` and `gh` are on the path and start. The check runs each one with `--version`, for at most 10 seconds. That call needs no network and no login. The check sets `DO_NOT_TRACK=1`, so `gh` and `bd` write no file in that call. On macOS, the `git` of Apple can write its own cache in the temporary folder of the user. A program that does not start is a `FAIL` with its full path and the first line of its error.
8. The versions of `bd` and `gh` are new enough. Each check runs only when its program starts. A version error with no text is still a failure. The check of `bd` can write the config file of `bd`.
9. On Linux with `agents.reap_leftovers` true, a systemd user scope starts. If none starts, one `WARN` line names the missing session, its effect on the steps and the cause. The exit code does not change. If one starts, the check prints nothing.
10. For each Claude runner with a `config_dir`:
    - the folder exists,
    - the usage read shows plan limits (a runner with no login fails with the login command),
    - its token is readable, when it has a Keychain entry.
11. The writer and tracker tokens, and the forge, as the start of a run reads them: each token loads, the writer token cannot change CI, and the forge has each ability that the project needs. A credential with a command runs that command. The gh config folder of this check is a temporary folder, and `doctor` removes it. No file stands where a run makes the gh config folder of a writer in the state folder. This check runs only when the config loads and the two checks of item 2 pass.
12. The [readiness checks](#readiness) of each project. A program check runs for each host that the project declares.

The last line is `skip`. It names what only a run checks: the item, the workflow file, the lock of an engine, what the database holds and the rights of the database role.

A login that is at or over a limit now gets a `WARN` line that names the window, the use, the limit and the time of the reset. The exit code does not change. A runner with no `config_dir` gets the line `usage limits of <name>`, which also warns when its usage cannot be read. A runner with a counted window gets the same line, which says that the doctor cannot read its usage.

### Wiring

The doctor command lives in `cli`. `cli` does not import a backend. `BuildInfo.Doctor` holds function values that `cmd/beehest` fills, among them:

- the Keychain reader, which runs `security` and never returns the token. A call of `security` stops after 10 seconds.
- the start of a program, with `--version`,
- the bd version check of the beads adapter and the gh version check of the GitHub adapters,
- the readiness checks,
- the checks of the tokens and the forge, which run the code of the start of an engine,
- the start of a test scope.

Each is required. The command refuses a `Doctor` with a nil value and runs no check.

## Readiness

`beehest doctor` and a run look for two faults before an agent step: a program of the gate that the gate host does not have, and a git that the sandbox cannot start.

### The programs of the gate

This check runs for a project with `needs`. One `sh -c` script runs `needs.setup`, then `command -v` for each program.

- On a build host over ssh, the script runs as a unit of the systemd user manager that beehest waits for. It gets the `PATH` and the shell of a job. It is no job: it takes no slot and leaves nothing on the host.
- On this machine, the script runs the way the gate runs: in the gate sandbox of the project when that applies, else in a plain shell.
- The result is one line that starts with a random mark, so no text that `setup` prints changes it.
- A script that does not reach that line gives `not checked`, never a missing program and never a pass. This covers a host that does not answer, a time limit and a `setup` that fails.
- A Slurm or SkyPilot host prints `skip`: beehest runs no script there outside a job.
- `command -v` finds a file that cannot run, such as a program for another processor, and also a shell builtin or function with that name.
- `setup` runs in the work root of the host, or in an empty folder on this machine, not in the clone. A `setup` such as `. ./env.sh` works in the gate and fails in the check.

### Git in the sandbox

This check runs for a project with the sandbox on. It takes the sandbox plan from the code that makes the plan of the step, for the runner of the step. `beehest doctor` has no step, so it checks each agent that the runners name.

- **OpenCode and Gemini.** beehest confines the whole CLI. The check starts the shell of the CLI under the enforcer, the read paths and the environment of the step. It runs `git --version` alone and at the start of a pipe, and both must print the same version. If they do not, and the sandbox closes the first git on the `PATH`, the check fails and names the folder for `sandbox_read`. If the sandbox opens that git, the check gives a warning, because the cause is not certain.
  On a Mac, the git of Apple in `/usr/bin` needs the folder of Xcode or the Command Line Tools. If `xcode-select` names none, the check fails, starts nothing and says to run `xcode-select --install` or to use another git.
- **Claude.** The CLI makes its own sandbox and the `PATH` of its shell, so beehest cannot start git the way a step does. The check starts nothing. It gives a warning when the first git on the `PATH` is in the home folder and neither the work folder nor `sandbox_read` opens it.
- **Codex.** It has no sandbox in beehest, so the check prints `skip`.

The shell is `SHELL` when that is `bash`, `zsh` or `sh`, else `sh`. Gemini always starts `bash`.

### The `sandbox_read` paths of an agent

This check runs for a project with the sandbox on and a runner of Claude. `beehest doctor` prints one `WARN` line for each `sandbox_read` path that the agent cannot read: a single file, a folder below a link of the home folder, or a path that is not on this machine. The line names the path and the step to take. A warning does not change the exit code. A path that stops a step fails the git check of the same agent, because that check takes the plan of the step (see [Refused paths](sandbox.md#refused-paths)).

### In a run

A run does both checks before the CLI of an agent step starts. It looks at the first host of `build_host` only.

- A missing program, a git that the sandbox closes, or a git of Apple with no developer folder ends the step as not started. The note names the program or the git and the setting to change.
- A check that did not run, such as on a host that does not answer, gives one line on the terminal and in the log that says `not checked`. The step starts, and the check runs again before the next agent step.
- A warning about git gives one line, and the step starts.
- `skip` prints nothing. A pass or a warning is kept for the run and the runner.

`beehest doctor` prints `FAIL` for a fault, for a warning and for `not checked`.

## Preflight

`preflight` asks whether the pull request that a caller is about to act on is still the one it expects. A check reads the pull request once and its head branch once, through a two-method `Reader` that the forge fills, and returns a `Result`.

### Stops

`Stop` is a closed set with a `Code`:

| Code | Stop |
|---|---|
| 0 | unchanged |
| 2 | refused |
| 3 | merged |
| 4 | closed |
| 5 | head moved |
| 6 | base changed |
| 7 | branch gone |
| 12 | head late |

`Check` tests them in this order: merged, closed, branch gone, head, base. A merged pull request still shows a head that looks fine, so the state comes first.

The claim stops are not in the package. They are the codes 8 (draft), 9 (held), 10 (claimed), 11 (assigned) and 13 (branch) of the library function `claim_stop`, which reads the pull request with `pr_read`.

Each stop carries lines that name the problem and the recovery.

### A head that the forge gives late

After a push, a forge can give the old head of a pull request for some seconds. So the engine, which knows its own pushes, reads the pull request again when the head is the one that its push of the expected head replaced.

- It reads at most 10 times, with 3 seconds between two reads. The wait is inside the recorded step, so a resume or a fork reads the record, and a cancel ends the wait.
- The `push` step records the head that its `expect` named. A push with no `expect` replaced the head that the push before it left on the same branch. When neither is known, the engine does not wait.
- Any other head is a moved head and stops at once.
- When the wait ends with the old head, the stop is head late. Somebody who puts the branch back to the old head gives the same answers, so the call never passes on that head. Only a read that gives the expected head passes.

`pr_review`, `merge` and `hand_off` wait in the same way. `pr_review` then fails and posts nothing. `merge` and `hand_off` defer the member, and `hand_off` puts its pull request back to draft.

### Refusals and read errors

- The expected head must be a full 40-character SHA. Any other length is refused and never compared.
- A failed read is a `ReadError`.
- A pull request with no state or head branch is a `ReadError`, because a null would pass as an open pull request.

Only a missing branch counts as branch gone. That is when the ref read answers HTTP 404 and a second read of the repository succeeds, because a missing repository gives the same 404. Any other failed read of the branch is a `ReadError`.

## Review poll

`review` answers one question for a reviewer: what needs me now? It declares the small interfaces it reads (`Reader`, `Own`, `Stacks`), and the forge fills them. It imports only `model`.

### Poll rows

`Poll` returns one `Row` for each thing that needs an answer.

A pull request is read once when others ask us to review it, when we reviewed it, or when it has other activity. It gets a kind from our last verdict: `NEW`, `CURRENT`, `WAITING`, `FOLLOW-UP` or `RE-REVIEW`.

- A `CURRENT` or `WAITING` pull request with a reply after our verdict is `REPLIED`.
- A review request on a `CURRENT` pull request makes it `RE-REVIEW`.
- A comment, a dismissed review and a draft review are not a verdict.

The poll also lists:

| Row | Meaning |
|---|---|
| `REPLY` | An issue or pull request where others spoke after us |
| `CI-RED`, `CI-NOT-RUN` | Our ready pull requests with a failed check |
| `OWN` | Our pull requests with a fresh review, an open thread or a standing change request |

A search that fills its limit is an error, because the list may be cut off.

### The verdict ledger in JSON

A row with a verdict of ours is also a ledger in the JSON output:

| Field | Meaning |
|---|---|
| `ours` | The state |
| `ours_at` | The commit that the review read |
| `ours_when` | The time it was submitted |
| `still_head` | True when that commit is the head |

The poll derives the ledger again each time and stores nothing.

### The deadline and the second ready mark

A `FOLLOW-UP` row has a deadline of 24 hours after the time of our review:

| Field | Meaning |
|---|---|
| `deadline` | The time of our review plus 24 hours |
| `due` | True when now is at or after the deadline |

At 23h59 the row is not due. At 24h00 it is due. The printed row shows `deadline=` and `due=`. If the time of our review is missing or is not a time, the poll stops with an `UnreadError`.

A draft row also shows `ready_marks` and `let_go`. `ready_marks` counts the times that someone other than the author marked the pull request ready. `let_go` is true from the second mark. The poll reads the marks of a draft only. The read of the marks is optional for a forge. A forge without it stops the poll on any draft.

### Sweep

`Sweep` lists our open pull requests with their change requests, open threads and base branch. A base branch that is not the integration branch gets a flag.

The sweep and the `OWN` rows read the forge once, through `OwnPulls`. A pull request with a list longer than one page is read again with the per-pull-request reads, so the batched answer and the single reads give the same rows. With `merge_holders = "related"`, a pull request with a change request or an open thread is read again too, because the batched answer does not say who wrote in a thread. A list that the single read also refuses for length prints `?` in the sweep and `unknown` in the poll.

A failed read stops the poll with an `UnreadError` that names the read and its cause. A page of unknown rows would hide the cause.

## Closing issues

The library `scope.star`, which a workflow calls before `batch_merge` of `lib/batch.star`, keeps the scope of the first review of an item. The remediation example has no tool for it. The first review row of the ledger records the issues that its pull request closes, as `remedy ledger add --pr` reads them.

### How the closed issues are read

| Pull request | Read |
|---|---|
| Into the default branch, GitHub forge | The `closingIssuesReferences` field of GraphQL. The list holds the issues linked in the sidebar as well as the ones named by keywords in the body. |
| Into any other branch (such as an integration branch) | The closing keywords of the body |
| A forge with no such read | The closing keywords of the body, in every case |

GitHub links a closing keyword only for a pull request into the default branch ([linking a pull request to an issue](https://docs.github.com/en/issues/tracking-your-work-with-issues/using-issues/linking-a-pull-request-to-an-issue)).

More than 100 issues is a refusal. The first review row of the ledger records its issues with this same read.

For a pull request into the default branch, one GraphQL read gives the list, the base branch and the default branch:

- A base branch or default branch that the answer lacks is a refusal.
- The forge keeps an issue when its repository is the base repository of the same answer. It refuses when it drops every issue of a non-empty list.

For the closing keywords of the body, a keyword must start at an ASCII word boundary, a rule of this tool. So `unfixed #3` closes nothing. Two spellings of one number, such as `12` and `012`, name one issue.

### Owner-added issues

The lane column of an `owner-add` row is the issue number. The words column is the reason of the owner. The command that adds the row is `remedy ledger add <key> <issue> owner-add --state <folder> --words <words>`.

An `owner-add` row never fixes a lane, so `Count`, `Prior`, `Rounds` and `Since` do not see it.
