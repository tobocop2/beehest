# Configuration

Part of the [beehest architecture](../architecture.md).

The config folder holds Starlark files that declare the agent limits, the runners and the projects. The loader validates them, and `BEEHEST_*` variables override the file values.

## Configuration

### Files of the config folder

| File | Calls |
| --- | --- |
| `runners.star` | `agents(...)`, `pool(...)`, one `runner(...)` for each login and one `price(...)` for each model with a declared price |
| `projects/<name>.star` | `project(...)` once, and a `host(...)` value for a project with a build host |
| `stubs/` | The generated editor stubs of the builtins. It holds no setting, and the loader does not read it. |

Each `.star` file is Starlark with the step limit of the workflow files. The limits and the runner of a step are keys of its block in the workflow file.

### `agents(...)`

| Key | Meaning | Default and limits | Override |
| --- | --- | --- | --- |
| `max_concurrent` | The global limit on agent processes. | | |
| `max_review_concurrent` | The same limit for the agent steps with edits = False. | | |
| `max_waiting` | The most items of one items queue that give their place back while they wait for a person, so that other items start. It does not change the limits of the two agent queues. More steps can pass the check of a cost cap at the same moment, so the amount over the cap can be larger. | Default: the value of `max_concurrent`. 0 means that a waiting item keeps its place. A negative value is refused. | `BEEHEST_AGENTS_MAX_WAITING` |
| `per_login` | The most agent steps that one login runs at once, in each of the two agent queues. The gate and merge queues keep one run for each repository. | Default 1. The least is 1. The most is the lower of `max_concurrent` and `max_review_concurrent`. | `BEEHEST_AGENTS_PER_LOGIN` |
| `concurrency` | The mode of the cap of the agents queue: `"static"` or `"adaptive"`. | Default `"static"`: the queue holds `max_concurrent`. Any other value is refused. | `BEEHEST_AGENTS_CONCURRENCY` |
| `max_turns` | The cap of turns for one agent run. | 0 means no cap. | |
| `max_budget_usd` | The cap of dollars for one agent run. A run that a stop or a crash of beehest or the context cap ends with no report of its cost counts at this cap when beehest cannot count its tokens. | 0 means no cap. The cost of such a run, or of a Claude Code run whose count of tokens is not whole, is then unknown, and the next step under one of the three caps below does not start. | |
| `context_window_tokens` | The context window of the agent model in tokens. The `max_context_percent` of an `agent` call counts against it. | Default 200000. 0 means the window is unknown, and no context limit fires. A negative value is refused. A model with a larger window needs the key set. | |
| `max_run_budget_usd` | The cap of dollars for the agent steps of one run in all. | 0 means no cap. | `BEEHEST_AGENTS_MAX_RUN_BUDGET_USD` |
| `max_tree_budget_usd` | The cap of dollars for the agent steps of an item tree in all: the root run and every run it spawns. A spawned run uses the cap of its root. | 0 means no cap. | `BEEHEST_AGENTS_MAX_TREE_BUDGET_USD` |
| `max_week_budget_usd` | The cap of dollars for the agent steps of all items in any seven days. The sum counts the agent steps that started in the last seven days, and a step that started exactly seven days ago counts. | 0 means no cap. The sum reads the ledger, so `retention_days` does not change it. Two steps that start at once can both start under the cap. | `BEEHEST_AGENTS_MAX_WEEK_BUDGET_USD` |
| `allow_uncapped_rounds` | When true, a round starts with no `max_week_budget_usd`, for a local model or a subscription. When false, the start of a round with no week cap is refused ([a round needs a cap](durable-loop.md#a-round-needs-a-cap)). | Default false. | `BEEHEST_AGENTS_ALLOW_UNCAPPED_ROUNDS` |
| `trace_parent` | When true, each agent process gets one W3C `TRACEPARENT` that names the run and the step. A `command` step gets none. The agent also gets the export variables of the engine that agent-runs.md lists ([agent runs](agent-runs.md)). | Default false. A value that is not true or false is refused. | `BEEHEST_AGENTS_TRACE_PARENT` |
| `reap_leftovers` | When true, a step that ends also stops the processes that it left behind, also those that left the process group with `setsid`. This covers agent steps, command steps, the project gate and the commands that run under the sandbox. On a Linux host with no systemd user session, the steps still run, keep the kill of the process group only, and the log holds one warning for the run of the engine. | Default true. False keeps the kill of the process group only. A value that is not true or false is refused. | `BEEHEST_AGENTS_REAP_LEFTOVERS` |
| `review_poll_minutes` | The minutes between two review polls. | 0 means no poll. | `BEEHEST_REVIEW_POLL_MINUTES` |
| `review_lookback_days` | The days that the review poll looks back for replies. | Default 3. The least is 1. The most is 365. | `BEEHEST_REVIEW_LOOKBACK_DAYS` |
| `retention_days` | The age in days at which `beehest run` deletes a finished run. | Default 7. 0 keeps every finished run. The most is 36500. | `BEEHEST_AGENTS_RETENTION_DAYS` |

### `pool(...)`

`pool(...)` sets the usage caps of the runners, in percent. Call it once. Each key is the name of a usage window that an agent reports, and each key is optional. `beehest run` picks the runner that is under every cap of its agent.

A step that names no runner uses the default agent. That is the agent of the first runner whose agent reports usage, else the agent of the first runner. For an agent with no usage report, `beehest run` picks its first runner that is not busy, else its first runner. No usage cap applies to it. The pick never moves to another agent.

Each agent declares its windows and the default cap of each. A cap applies to every agent that declares its window. A cap on a window that the agent of a runner does not report does not apply to that runner. Two agents that declare one window name declare one default.

A key that no agent declares is refused, and the message lists the names. A key that ends in `_max` after the name of a declared window, such as `five_hour_max`, is refused too, and the message names the form `five_hour = N`.

| Key | Meaning | Default and limits | Override |
| --- | --- | --- | --- |
| `five_hour` | The cap for the five-hour usage of a Claude runner. | Default 90. Above 0 and up to 100. | `BEEHEST_POOL_FIVE_HOUR_MAX` |
| `seven_day` | The cap for the seven-day usage of a Claude runner. | Default 95. Above 0 and up to 100. | `BEEHEST_POOL_SEVEN_DAY_MAX` |

The override of a window is `BEEHEST_POOL_<NAME>_MAX`, with the name of the window in upper case.

### `usage_window(...)`

`usage_window(...)` declares a usage window that beehest counts from its own ledger, for an agent whose CLI reports no usage. Call it once for each window. An agent that reports its own usage is refused: the engine never replaces a reading that the CLI gives.

The window is one cell of a fixed grid that starts at `anchor` and repeats every `hours`. The calls of a login that started in the current cell are counted against `budget`. A call that runs in this engine is not counted yet. A call that runs in a second engine, or that a dead engine left, is counted: as one call, and in a `usd` window at its cost cap. With no cost cap it adds nothing to a `usd` window. A finished call with no recorded cost adds nothing to a `usd` window, so the percent of that window can be too low. The reset time is the end of the cell. The percent goes through the same pick and the same cap as a reported window: `pool(<name> = N)` sets the cap, and `BEEHEST_POOL_<NAME>_MAX` overrides it.

| Key | Meaning | Default and limits |
| --- | --- | --- |
| `agent` | Required. The agent whose calls are counted. | An agent that reports no usage. |
| `name` | Required. The name of the window. | A name that no other agent declares with another default. |
| `hours` | Required. The length of the window in hours. | From 0.01 to 720. |
| `budget` | Required. The amount that is 100 percent, in `unit`. | A finite number above 0. |
| `max` | Required. The default cap in percent. | Above 0 and up to 100. |
| `unit` | What is counted: `usd` or `calls`. | `usd`. `usd` is refused for an agent that reports no cost. |
| `anchor` | The start of the grid, as RFC 3339 text. | 2026-01-01T00:00:00Z. |

A step of `workflow.star` may name `fallback = {"model": ..., "runner": ..., "free": True}`. While the pool refuses a call with a known reset time, the call runs on the fallback and the run does not sleep. When a usage limit stops a run, the step runs again on the fallback at once. An overload, or a limit of the provider with no reset time, still waits on the same runner. If the runner and its fallback are both spent and neither reports a reset time, the call fails. A fallback that is not `free` is refused, and a fallback run whose CLI reports dollars ends the item with a REFUSE. An estimate that beehest makes does not. A call that resumes a session runs on the runner that made the session, so it does not switch. The dry run records the fallback beside the model.

A resume follows three rules for such a call. An agent run that started keeps its runner and its model, whatever the file says now. Only a new start of a call chooses a runner, directly before it starts, from the file that the run has then. The new start goes on with the runner of the last start of the call while the file still names that runner and its model, and else the engine judges the runners again.

This is what you see after a resume:

- A call that did not finish on the free fallback stays there, also when its own runner has room again.
- It also stays there when the file names another own runner. To move it, change or remove the fallback in the file.
- If you edit the file between a stop and a resume, give each agent call a name of its own, so that each call goes on with its own runner when its line moves.
- A call that finished keeps its result when the file changes or removes its fallback. No agent starts again.
- **If the file removes the fallback, a call that did not finish goes on with its own runner, at the normal cost of that runner.**

### `runner(...)`

`runner(...)` declares one agent login. Call it once for each login. Each name is used once.

| Key | Meaning |
| --- | --- |
| `name` | Required. The label of the runner. |
| `agent` | Required. The agent CLI: `claude`, `codex`, `gemini` or `opencode`. |
| `config_dir` | Optional. The config folder of the login. beehest sets `CLAUDE_CONFIG_DIR` to it for a Claude run. `~/` is the home folder. An empty `config_dir` means the default folder of the CLI under the home folder (`~/.claude` for Claude, `~/.codex` for Codex). beehest sets `CODEX_HOME` to it for a Codex run. For Gemini, `config_dir` is the folder that holds `.gemini` (the home folder when it is empty), and beehest sets `GEMINI_CLI_HOME` to it. Its skills are in `.gemini/skills` of that folder. OpenCode has no default folder: set `config_dir` to its data folder, which beehest passes as `XDG_DATA_HOME` (usually `~/.local/share`). The transcript of a session and the skills of a step come from that folder. `beehest check workflow --dry-run --project <name>` checks that the folder of each runner holds the skills that the prompts declare (see [the skills of a step](sandbox.md#the-skills-of-a-step)). A runner with no `config_dir` and no default folder, or whose folder does not exist, does not start. |
| `keychain` | Optional. The name of the macOS Keychain entry that holds the login token, for a machine with no logged-in profile. |
| `base_url` | Optional, only for `codex` and `gemini`. The address of the model server that the CLI calls, such as `http://127.0.0.1:4000/v1` for Codex or `http://127.0.0.1:4000` for Gemini. It takes `http` or `https` with a host, and no login, query or fragment. See [a model server of your own](sandbox.md#a-model-server-of-your-own). |
| `api_key_env` | Optional, needs `base_url`. The name of the variable of beehest that holds the key of that server, never the key itself. The name must mark a secret, such as `LOCAL_MODEL_KEY`, and the value must have 8 characters or more. A variable that no step gets, such as `GH_TOKEN`, is refused. A step does not start when the variable is not set. |

### `price(...)`

`price(...)` declares the price of one model. Call it once for each model. Only `runners.star` takes it.

| Key | Meaning |
| --- | --- |
| `model` | Required. The exact text of the `model` keyword of the `agent` call. |
| `input` | Required. The dollars for one million input tokens. |
| `output` | Required. The dollars for one million output tokens. |
| `cached_input` | Optional. The dollars for one million input tokens that the provider served from its cache. 0 or absent charges them at the `input` price. |

A price is a finite number, 0 or more. The loader refuses an empty model, a second call for one model, a missing required key and an unknown key. A declared price replaces the row of the same model in the table that ships with beehest. No environment variable overrides it. beehest reads it when it starts.

A CLI that reports a positive dollar amount wins over the declared price. A CLI that reports 0 gives no price: OpenCode reports 0 for every model that it has no price for.

A price of 0 for `input`, `cached_input` and `output` means that the model is free. A free price also covers the earlier steps of that model whose cost is unknown: a cap check reads the model that the records of the run hold, and counts those steps as free. The check changes no record, so `status` still shows the cost as unknown, and a removed declaration makes it unknown again. A step stays unknown when the retention deleted the records of its run. Any other price counts for the steps that start after beehest reads it.

```starlark
price(model = "myhost/local-coder", input = 0, output = 0)
price(model = "vendor/big", input = 3, cached_input = 0.3, output = 15)
```

### `project(...)`

The project arguments are `repo`, `source`, `tracker`, `claims`, `forge`, `base_branch`, `gate`, `gate_steps`, `test_report`, `notify`, `notify_timeout`, `pin_file`, `gate_program`, `visibility`, `sandbox`, `sandbox_read`, `sandbox_deny`, `sandbox_enforcer`, `gate_network`, `gate_allow_write`, `gate_env`, `pr_label`, `max_spawn_depth`, `lane_start_gap_minutes`, `security_alerts`, `needs`, `trusted_authors`, `merge_holders` and `build_host`.

`needs` names the programs that the gate calls, such as `needs = {"programs": ["yq", "jq"]}`. A name is one word that does not start with a dash. `setup` is optional: it is the shell text that the gate command puts before itself, such as `"export PATH=$HOME/go/bin:$PATH && "`, so that beehest looks on the `PATH` of the gate. `beehest doctor` and a run look for each program before the first agent step. See [the readiness checks](runtime-checks.md#readiness). A project with no `needs` has no program check.

`security_alerts` is `True` or `False`. It defaults to `False`. When it is `True`, a merge reads the open security alerts of the pull request at the gated head, and refuses before any write when one is open. A read that fails also refuses. The start refuses a project whose forge cannot read security alerts, or whose code scanning is off. See [the forge abilities](forge.md).

`gate_env` is a list of the names of environment variables, such as `["JAVA_HOME", "GOFLAGS"]`. It defaults to an empty list. A gate that runs in the sandbox gets a short list of the variables of beehest and the variables that `gate_env` names (see [The variables of the gate](sandbox.md#the-variables-of-the-gate)). An entry is a name with no value. The config refuses `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`, `GITLAB_TOKEN`, `CI_JOB_TOKEN`, the login variables of the agent CLIs (`CLAUDE_CODE_OAUTH_TOKEN` and `OPENCODE_PASSWORD`), `SSH_AUTH_SOCK` and `BEEHEST_DATABASE_URL`. The key has no environment variable and no flag.

`max_spawn_depth` is the deepest level below the run a user started at which `spawn` may start a run. It defaults to 3, so a research desk can spawn sources and each source can spawn claims. A project that must not fan out further than one level sets 1. A value below 1 is refused. `beehest check workflow --project <name> --dry-run` uses the cap of the named project.

`lane_start_gap_minutes` is the least number of minutes between the starts of two lanes. A lane is a run that the `spawn` of a round starts. The key limits how often a lane starts, and `vars.round.lane_cap` limits how many run at once. It takes a whole number from 1 to 1440. A project with no key has no limit, and any other value is refused. See [the start limit of a project](workflow-files.md#the-start-limit-of-a-project).

`trusted_authors` names the accounts whose issues, pull requests and comments count as the owner's, such as `{"your-login": 1234567}`: each login with the number of its account. A project with no key trusts only the owner of the repository. In the repository of an organization, list your own account to run your own issues. On GitHub, `gh api users/your-login --jq .id` prints the number, and the refusal of an item prints it too. The config refuses a name that is no exact login, a number below 1, two entries for one account, and the key in a project whose tracker and forge read no author by account or read the accounts of two systems. Read [the accounts that a project trusts](trust.md#the-accounts-that-a-project-trusts) before you list another person.

`merge_holders` names whose change requests, approvals and review threads hold the merge of your own pull request. It is `"anyone"` or `"related"`, and it defaults to `"anyone"`. With `"related"`, an account with no relation to the repository and no push access does not hold the merge. Use it for a public repository, where each account can write a review. The start refuses `"related"` on a forge that cannot tell the accounts apart: only GitHub can. See [whose reviews hold a merge](trust.md#whose-reviews-hold-a-merge).

`pr_label` is the label of every item pull request that the `pr_open` step opens. It defaults to `made-by-beehest`, and an empty value is refused. The forge creates the label first when the repository has none. The sync and integration pull requests of the remediation example carry the same label, because the steps `round_sync` and `integration_pull` read the `pr_label` of the project.

A step of `gate_steps` is a command, or a dict with the keys `command`, `report` and `timeout`. `report` is the glob of the JUnit XML files of the step. A list needs at least one step with a `report`, and holds at most 96 steps. A step name holds at most 64 characters. `test_report` belongs to a project with a `gate` string, and the config refuses it next to `gate_steps`. The keys `test_command` and `test_paths` do not exist: a step of the project that needs them sets them in its own command line (see [the new-tests check](gate.md#the-new-tests-check)).

`gate_program` is a list of the repository paths that hold the program of the gate, for example `["scripts/", ".go-test-coverage.yml"]`. A directory ends in `/`. The default is an empty list, and the gate then runs as before. When the list is not empty, the config adds the default list of the files that the gate tools read, such as `Makefile`, whatever the gate commands say. The owner list only adds to the default and never removes a name from it. See [Gate program](gate.md#gate-program) for the default names. An entry uses only the characters A-Z, a-z, 0-9, `.`, `_`, `-` and `/`. The config refuses an entry that is empty, absolute, holds `..`, holds a character outside that set (a space, a control character, a non-ASCII character, a glob character, a leading `:`), is `.`, has a component equal to `.git` in any case, or is not a plain path. It refuses a duplicate, an entry whose path components start with the components of another entry (`scripts` and `scripts/x`, or `a` and `a/b`). It also refuses a default name that an entry names as a directory, such as `Makefile/`. An entry that repeats a default name is legal. A project with no `source` and no `forge` refuses the key, because the program is read from the base branch. A path that the base branch lacks is legal: it means that the path must stay absent. `beehest check config`, `beehest check workflow` and `beehest run` load the key the same way. A gate on a build host and a local gate use the list (see `gate.md`). The key has no environment variable and no flag.

`notify` is a list of strings: a program and its arguments, for example `["ntfy", "publish", "beehest"]`. A wait for the owner is a `wait`, the wait for the owner after a gate job is lost, or the wait of a `merge` that asks the owner to decide a scope, or the wait of a `merge` with `hand_off` for the owner to merge. When one opens, the engine runs the list once and adds two arguments, the item id and the question. It also runs the list when an item run fails or stops and when a round ends, with a text in place of the question; see [the notices of an end](#the-notices-of-an-end). The engine runs the program with no shell, so each argument stays one word. It runs the program in a new empty folder, whatever worktree the item has, and removes the folder when the program ends. It stops the program after `notify_timeout`. A program that fails, does not start or hangs gets a line in the log and never fails the wait. beehest keeps only the last 16 KB of what the program prints and drops the rest while it runs. A reminder, a timeout and a dry run send no notice. A lost-job wait that opens again sends one notice for each opening. A `merge` with `hand_off` that is canceled and cannot return a ready pull request to draft sends a notice that names the item. A project with no `notify` sends no notice. A run that waits for the owner resumes cleanly if you add or remove `notify` meanwhile: it sends no late notice and it does not repeat one. The config refuses a `notify` that is not a list of strings, an empty list and a list whose first item is empty.

`notify_timeout` is the time that the notify program may run, as a duration such as `"30s"` or `"2m"`. It defaults to `"30s"`. Raise it for a notify service that is slow to answer, such as a push service behind a slow link. The config refuses a value that is not a duration from `1s` to `10m`, and the refusal names the key and the range. It also refuses `notify_timeout` in a project that sets no `notify`, because the limit would apply to no program. The engine stops a program that passes the limit, logs a line, and opens the wait as usual. The key has no environment variable and no flag.

#### The notices of an end

The engine sends one notice when an item run fails, one when a step stops an item run before it is done, and one when a round ends. A round ends when its last pass asks for no next pass. A pass that asked for the next one sends none, also when a step stops it. It also sends one when an item run stops for good because the engine started it too many times. The text is one line. For an item it names the item, the cause and the next command:

```
Item 12 failed: "the gate failed 3 times". Run beehest resume 12 to continue it from its last finished step.
Round round/main ended: 7 done, 1 failed, 2 waiting. Run beehest status to see each item.
```

- **The cause.** beehest removes the secrets that it knows and the login of an address, puts the text on one line, and cuts it at 200 characters. The cause can hold text of an issue or of an agent. It stands in double quotes, and a double quote inside it becomes a single one.
- **One cause, one notice.** The notice of a failure waits one minute. The item runs of one project that fail or stop in that minute with the same cause give one notice, which names the first item and the number of the others. The engine compares the whole cause and leaves out only the id of the item itself, so a failure with another cause gets its own notice.
- **A run that stops for good.** The workflow library gives a run up after 100 recoveries and tells no hook. The engine reads for such runs before it sends notices. For each one it releases the claim, keeps the worktree, records the notice and marks the run with the time of the give-up. So a restart sends no second notice, and a run that is resumed and given up again sends a new one. A project with no `notify` gets the release and no notice. A child run that is given up sends a notice as each other run does. Runs that were given up with the same cause at the same time share one notice. A given-up run that a later run of its item replaced gets no release and no notice.
- **No notice.** A run that a person canceled, a run that is done and ends no round, a start that beehest refuses before the run exists, a dry run and an engine that stops send none. A run that waits for a person sends the notice of its question only. A run that waits at a cost cap is still open and sends none.
- **A restart.** The end of a run is a row of `ledger.db` until its notice went out, so a crash loses no notice: the next engine of the state folder sends it. If the engine dies after the program ran and before the row is gone, the next engine sends the notice a second time. If the project has no `notify` any more, the engine drops the notice.
- **A stop.** An engine that stops sends the notices that wait at once. `beehest run` gives all of them together the time of `notify_timeout` and one second more. If notices of several projects wait, the longest `notify_timeout` counts. `beehest serve` gives all of them 5 seconds together. The next engine sends the rest. An engine that lost its Postgres database sends none and ends a notify program that runs, and the next engine on the database sends them.
- **A failed program.** A program that fails, does not start or hangs gets one line in the log and is not run again. If the stop of an engine cuts the program, the next engine runs it again. It changes no result and holds no slot of an agent or a gate.
- **No `notify`.** A project with no `notify` sends nothing, and the start of a round says so in one line.

The project also takes the config block of the adapter that it chooses. The adapter declares the keys of its block, and the config passes the block to the adapter unread. The beads adapter declares the `beads` block with one key: `beads = beads(prefix = "proj")`. A project that chooses the beads tracker or the beads claim store must give the block. The `forgejo` adapter declares the `forgejo` block with one key: `forgejo = forgejo(url = "https://git.example")`. A project with `forge = "forgejo"` or `forge = "gitea"` must give the block, and it must declare a `writer` credential. The config refuses a block of an adapter that the project does not choose, and the refusal names the adapters that the project does choose.

Each tracker claims the item ids that it owns. The GitHub tracker claims the bare numbers. The Trello tracker claims the ids that start with `tr-`. The beads tracker claims the ids that start with the `prefix` of its block and a dash. The Jira tracker claims the ids that start with the `project` of its block and a dash. The local tracker claims every other valid id. The match is case sensitive. The config refuses two different trackers that claim the same ids, or one prefix that starts with another, and the refusal names both trackers and the prefix. Two projects of one tracker never collide. The refusal comes at config load, before any agent starts.

The Trello adapter declares the `trello` block with four keys: `trello = trello(board = "<id>", closed_list = "Done", key_file = "~/.config/beehest/credentials/trello-key", token_file = "~/.config/beehest/credentials/trello-token")`. A project that chooses the Trello tracker must give the block. The two files follow the rules of `credential(file = ...)`. The loader refuses a project whose tracker has no parent link and whose workflow reads a parent.

The `host` call takes the block of the host adapter in the same way. The `skypilot`, `ssh` and `slurm` adapters each declare their own block, for example `host = host(provider = "ssh", disk_floor_gb = 50, ssh = ssh(user = "ci"))`. The `host` call also takes `lost_job_wait`, a duration from `"1m"` to `"24h"` with the default `"60m"`; see `docs/design/hosts.md`. It takes `lost_after` and `stop_limit` too, two durations above zero with the default `"5m"`; see `docs/design/hosts.md`. On an `ssh` host it takes `cleanup_command`, a command that frees disk space when the host is under its floor; see `docs/design/hosts.md`. It takes `gate_slots` too, the number of gates that the host builds at once, from 0 with the default 1; see `docs/design/hosts.md`. It takes `limits` too, a dict from a host of the `build_host` list to the slot counts and load limits that differ on that host; see `docs/design/hosts.md`. A count in `slots` is a whole number from 0, or `"all"` on an `ssh` host for a class whose jobs have the host alone; see `docs/design/hosts.md`. It takes `max_memory_pressure`, `target_load` and `slot_memory` too, which set when a job of an `ssh` host takes a slot and how much memory its unit may use; the default of each is off, `slurm` and `skypilot` refuse them; see `docs/design/hosts.md`. It takes `credentials` too, whose only value is `"none"`: the host gets no SSH agent, key, X display, Kerberos credential or secret variable of the owner, and `beehest check config` checks the ssh config of the host for it; the `ssh` and `slurm` providers accept it and the `skypilot` provider refuses it; see `docs/design/hosts.md`. It takes `setup_command` too, a command that runs once in a clone of the project when SkyPilot creates the cluster; only the `skypilot` provider accepts it; see `docs/design/hosts.md`. The block for `"local"` takes only `disk_floor_gb`, `disk_wait_minutes`, `max_run`, `slots` and `gate_slots`, and no `provider`; see `docs/design/hosts.md`. The config refuses the block of a host adapter that `provider` does not name, and the refusal names the block and the provider. The adapter reads and checks its keys when it builds the host.

The project also takes `credentials`, a dict from a role name to a `credential(file = ...)` or `credential(command = [...])` block. The only role is `"writer"`. A `file` lies in `~/.config/beehest/credentials/`, has mode 0600 and the user as owner, in a folder of mode 0700. A project with `credentials` starts only when its `source` is empty or an `https://` address: the token serves https only, so ssh, `host:path`, `git://`, `http://`, `file://` and a local path are refused at start. The loader writes the scheme and the host of a `source` in lower case. A `command` runs once at start with no shell and sees only `PATH`, `HOME` and `USER`. The token is the trimmed output, on one line. The key is optional. See [trust](trust.md#credential-config).

`credential` also takes `ci_locked`, `True` or `False`, default `False`. The owner sets `ci_locked = True` to state that a fine-grained writer token has no Workflows permission, which the engine cannot read. At start, the engine refuses a writer token that the forge shows can change CI, whatever `ci_locked` says. It starts with a token whose permission the forge does not show only when `ci_locked = True`. The config refuses a value that is not `True` or `False`, and the refusal names `ci_locked`. See [trust](trust.md#the-ci-lock).

The project also takes `vars`, a dict of the settings of one workflow. It is optional and is empty when left out. The engine reads two keys, `ci_once` and `allow_no_checks`. When `ci_once` is the boolean true, the engine cancels the Actions runs of the lane branches and runs Actions once on the integration pull request after the host gate at the tip is green (see [`ci_sweep`](workflow-files.md#ci_sweep)). The Actions checks then do not count in a lane merge, and a forge with no workflow runs ability is refused at the start. When `allow_no_checks` is the boolean true, a merge goes on for a head on which no check passed, and `pr_checks` gives `success` for a head whose checks are all skipped (see [the checks of a merge](merge.md#checks)). Set it for a project with no CI, or for one whose path filters can skip every job. When `allow_no_checks` is a list of names, such as `["bot job"]`, each check with one of these names may stay skipped when a merge marks a draft ready (see [the checks of a draft](merge.md#the-checks-of-a-draft-that-the-merge-marks-ready)). A list does not change `pr_checks`, and the merge still needs a passed check. Any other value of the two keys leaves the setting off. The engine reads no other key and no value. The remediation example reads its people, epics, rules, limits, traps, changelog, `ci_wait` and `private_names` from `vars`. The example checks each of these keys once, at the start of a run and before any step: a list or dict of the wrong type or with a blank entry, a `changelog` that is not a relative path to a file (no leading `/` or `./`, no `..`, no trailing `/`), a `ci_wait` that is not a dict of `require`, `every` and `rounds` (see [the CI wait](workflow-files.md#the-ci-wait-of-examplesremediation)), a `private_names` with a wrong name (see [workflow-files.md](workflow-files.md)). Each refusal names the key. A refusal of `private_names` never prints the value.

If a project file writes `people`, `epics`, `gate_files`, `conventions`, `brief_rules`, `stacked_rules`, `limits`, `traps`, `token_rules` or `changelog` at the top of `project()`, the loader refuses the file. The message names the key and says to move it into `vars`.

The `vars` keys must be strings. The values must be `None`, a bool, a string, a number, a list, a tuple or a dict, nested to any depth. The loader refuses a function, a non-finite number and a key that is not a string, because a run records the facts as JSON. A workflow reads `vars` with `facts().vars`.

#### The round settings

The engine has no round settings. The remediation example keeps its own under the key `round` of `vars`: `vars = {"round": {...}}`. With no `round` key, the example queues every open item. The function `settings` in `examples/remediation/workflow.star` reads `facts().vars` and refuses a missing or wrong setting with a message that names the key and the fix. The loader checks none of them.

| Key | Rule |
| --- | --- |
| `base` | Required. The branch of the round, such as `integration/r2`. The round id is `round/<base>`, and `stream/<name>/<base>` for each stream of a round with `streams`. |
| `owner` | Required. The login of the owner. |
| `fix_rounds` | Required. A whole number of 1 or more. |
| `lane_cap` | Required. A whole number of 1 or more: the lanes of the round that work at once. A pass starts at most this number less the open lanes. A lane that waits for an answer counts until it gives its place back, which at most `agents.max_waiting` items do. An answered lane goes on at once, so the open lanes can be above this number until lanes end. No new lane starts while the number is at it or above. |
| `label`, `items` | Required with no `streams`: set exactly one. With `streams`, each stream block sets one and the round sets neither. `label` is the tracker label that marks the items of the round. `items` is a list of item ids. The example refuses neither, both, a blank label and an id that is not an item. |
| `next_base`, `base_result` | Optional text. Empty when left out. |
| `owner_email` | Optional text. Empty when left out. The address that the commits of the round carry. An item whose folder has another `git config user.email` stops before its first agent step. A merge and a hand-off refuse each pull request while it is empty. |
| `acceptance` | Optional text. The path of a script. After each batch that lands an item, the round runs `sh <acceptance>` on the build host with a limit of 30 minutes. When the build host is another machine, use the absolute path of a script on it: the step gets no files of the repository. A script that fails stops the round. Empty means none. |
| `ledger_dir` | Optional text. The path of the folder of the lane ledger, on the machine that runs the engine. Empty means none, and the admission check is off. A folder turns it on: before each implement agent, the step `admit-implement` runs `remedy admit impl` over the ledger, and exit code 1 or 2 ends the item with the lines of the tool. The plan then writes the output `new_behavior`, and an answer other than `no` holds the item until the ledger has a design row for it. A design decision of the review loop adds that row. The check needs `acceptance` and `base_result`: with either one empty, the tool refuses. |
| `union_gate` | Optional list of words. The program that gates the union of a batch, in place of the gate of the project. Empty means the gate of the project. |
| `integration_pr` | Optional. A whole number of 0 or more. 0 means the round finds the pull request. |
| `requeue_minutes` | Optional. A whole number from 0 to 1440. The default is 10. While child runs are open, the round reads the queue again after this many minutes and spawns each ready row into a free lane, so a free lane does not sit idle until a child ends. The open children keep running. Each timer pass is a full pass: it runs the trunk sync and the `queue-audit` agent step, so a round with an open child runs one agent each time the timer ends (every 10 minutes by default). Set `requeue_minutes` to a larger number to run the agent less often. 0 turns the timer off: the round then reads the queue, and runs the agent, only when a child ends. The timer does not run during the wait for the owner. |
| `approvers` | Optional list of logins. The people whom the round asks to approve the merge of work of the owner login, with the wait `approve-<item>` (`approve-sync-<pr>` for a sync pull request). Each login differs from the owner, because the merge never counts an answer of an own login. Empty means the round asks nobody, and the work lands only on an approving review of the head by the owner, a member or a collaborator in the forge. |
| `merge` | Optional bool. The default is false. With `streams` set the example refuses it: `merge_stream` says who merges. |
| `streams` | Optional dict from a stream name to a block. With none, or an empty dict, the round has no streams. A stream is a name, a tracker label or a list of items, and optional overrides of the lane cap, the fix rounds and the step models, so two streams can share one repository and one base. The name is letters, digits, `_` and `-`, starts with a letter or a digit, and has at most 32 characters. A block takes only `label`, `items`, `lane_cap`, `fix_rounds`, `requeue_minutes`, `handoff_percent` and `steps`, and one of `label` and `items`. A key that the block leaves out takes the value of `vars.round`, and the `steps` of a block replace the entry of each step they name. Every other setting is shared and read by the merging stream. With `streams` set, `vars.round.label` and `vars.round.items` are refused, and so is a label that two streams share, an item that two streams list, and a review step of the merging stream with the family of the `implement`, `fix` or `fix_late` step of another stream, unless `review_family_waiver` holds a reason. Labels compare after trimming and case folding, so `Land` and ` land ` are one label. `settings(project, stream)` of the example returns the settings of the stream named in its second argument, with `merge` true for the merging stream only, and it refuses a name that is not in `streams`. The round and each child run of the example pass their stream, and a child run of an item that no stream selects is refused. Only the merging stream writes to the base: it syncs the trunk, lands the approved items, keeps the integration pull request and cuts the next round. Another stream hands each item that it approved to the merging stream: it posts one review comment on the pull request at the approved head, then puts the label of the merging stream on the issue and removes its own label. The merging stream reviews and gates that pull request itself before it lands. An item whose id is no issue number, and an item for a merging stream that has `items` and no label, are not handed over, and the text of the waiting round names each one with the step of the owner. `streams` with the tracker `local` is refused, because that tracker keeps no labels. One stream owns each item: when two streams select it, the merging stream owns it, else the first of them by name, and the other streams leave it. |
| `merge_stream` | Required with `streams`, and refused without it. The name of the one stream that lands the approved items: a text that is a key of `streams`. A list of names is refused, so two streams cannot both merge. |
| `hand_off` | Optional bool. The default is false. Set it when the owner merges the approved pull requests: the round calls `hand_off`, which runs the guards of the merge, marks them ready and waits for the owner, and lands none itself. It needs `owner_email`. An item whose pull request is closed, whose head moves after the ready mark, or that gets a change request, a conflict or an unresolved thread holds with the reason. It takes effect only when `merge` is true. |
| `issue_headings` | Optional list of texts. The headings that the body of each filed issue holds, for example `["## Problem", "## Solution"]`. Each heading must be a whole line of the body. A finding whose body lacks one is refused before any issue is filed, and the refusal names the finding and the heading. Empty means the check is off. The check covers the findings of the settle step and the uncaused reds of the lanes. Do not list "## How it was found": the filing step appends it after the check. |
| `hold_people` | Optional list of logins. The people who can answer a hold of an item, each with a comment on the issue of the item. Two questions are no holds: the ruling after the last round, and the question about a gate that gave no result. `beehest answer` takes the answer to these two and records no name. One answer is enough. Do not list the login that beehest posts as: the wait refuses it. An item whose id is no issue number is refused before its first agent step. With none, `beehest answer` takes the answer and records no name. |
| `base_reds`, `allow_paths` | Optional lists. The globs of `allow_paths` follow [the setting `allow_paths`](agent-runs.md#the-setting-allow_paths) of an `agent` step, which lists the patterns that it refuses. |
| `base_reds_file` | Optional. A path from the folder of the round. The default is `../base-reds-<base>.md`, with each `/` of `base` written as `_2F`. It lies in the folder of the project and outside every item folder, and each round has its own file. A file in the folder of the round is a change that is not committed, and the gate refuses the folder. A relative path that leaves the folder of the project, such as `../../reds.md`, is refused. The file is the record for the owner: the lanes get the same list in the data file of their step. |
| `lane_kind` | Optional: `impl` (the default), `papers` or `design`. A `papers` or `design` round needs a non-empty `allow_paths`. |
| `steps` | Optional dict from a step name to `{"model": text, "runner": text, "family": text}`. A step that sets a model or a runner must set its `family`, the name of the model family, as non-blank text. The product keeps no table from a model name to a family. Families compare after trimming spaces and folding case, so " Claude" and "claude" are one family. A step that sets neither has the family `claude`. A step may also name `fallback`, a dict `{"model": text, "runner": text, "family": text, "free": True}`: each agent call of the step passes it on, so the call runs there while the usage window of its own runner is spent. Two calls of the example pass none, because each resumes a session and a resumed session stays on its runner: the note call of a hand-off, and the fix call that carries an answer. All four keys are required, and its runner differs from the runner of the step. The family of a fallback is a family of the step too, and a step with a fallback counts as a step that names its family. The review sweep of `implement` passes its fallback, so the runner of that fallback needs a skill-load line: with none, the lane is refused before the plan agent. The steps are `plan`, `implement`, `review`, `fix`, `fix_late`, `design`, `take_review`, `sync_review`, `sync_resolve`, `queue_audit` and `settle`. The claim audit and the domain audit of the example, which read an item before the plan, use the model, the runner and the fallback of `queue_audit`. When `queue_audit` names no runner and `plan` names one, the domain audit uses those three of `plan`. A step that the dict leaves out keeps its default model and the pool pick. A review step of the same family as the `implement`, `fix` or `fix_late` step is refused, and the error names both steps, unless `review_family_waiver` holds a reason. See "The steps and the limits" in `durable-loop.md`. |
| `review_family_waiver` | Optional text. The reason that the review step may run on the family of the implement, fix or fix_late step. An empty or blank text is no waiver. Two steps that both name no `family` are the default tiers, which are one family. For that pair a project with no waiver gets "Claude Code tiers: one family by design". A pair in which a step names its `family` needs the waiver of the project. A waiver that the project states and that lets a review pass is published to the run under the key `review_family_waiver`, and `beehest status --events` shows it. |
| `design_after` | Optional. A whole number from 1 to 100. The default is 2. |
| `void_reruns`, `void_asks`, `escalate_after` | Optional. A whole number from 0 to 100. The defaults are 2, 3 and 3. |
| `handoff_percent` | Optional. A whole number from 1 to 85. The default is 80. The share of the context window at which the implement step, its sweep and each fix hand the item to a fresh agent. The window is the setting `agents.context_window_tokens`, which the engine reads and a workflow cannot. A window of 0, and the OpenCode adapter, report no context, so the share never fires. The example also writes the number to the data file of the plan, the implement step, each fix and each review, and their prompts tell the agent to stop at that share of its window. |
| `agent_idle_minutes` | Optional. A whole number from 1 to 1440. The default is 60. An agent step that writes no output for this many minutes ends, and its item stops with a reason that names the step. A wait inside one tool call writes no output, so keep the number above the longest command that an agent of the project runs in one call. A run records the value when it starts, so `beehest resume` continues a failed item with the old value. For a new value, run `beehest cancel <item>`, then start a new attempt of the item. If `beehest run` started the item and no run of it has pushed its branch yet, `beehest fork <run id> --from <step> --vars <file>` also works and keeps the steps before that step. After the first push, use the cancel and the new attempt: a fork refuses to push to a branch that an earlier run pushed to. The file holds the whole `round` value, because a fork replaces each top-level key of `vars`. A fork refuses an item that a round started. |

The example refuses any other key under `round`.

`beehest check workflow --project <name> --item round/<base> --dry-run` walks pass 0 of the round, which ends at `next_pass`. Add `--dry-run-pass <n>` to walk pass `n` instead, such as pass 1 to see the host start and the queue read.

### What the loader refuses

- A top-level variable other than a `def` function or a name that starts with `_`. The loader names its position, because a config value belongs inside a constructor call.
- A `host(...)` call, or the call of a host adapter block such as `skypilot(...)`, that no argument holds.
- `print`.
- An old `.hcl` file. The refusal names the file.

### `beehest init`

`beehest init` runs in the top folder of a git repository. Git decides: a subfolder, a folder with an empty `.git` folder inside a repository, a bare repository and the inside of a `.git` folder are refused. If git is not on PATH, init says so. It writes `projects/<name>.star` into the config folder, and `workflow.star` and `prompts/` (`plan.md`, `implement.md`, `review.md`, `fix.md`) into the repository. The workflow and the prompts are the files of `examples/local`, with the model in the line `MODEL` of the workflow. A config folder with no `runners.star` gets one with a runner of the agent.

The agent is `--agent`, else the default agent of `runners.star`, else the one agent CLI on `PATH`. With no agent on `PATH`, or with more than one, init writes nothing. A `runners.star` with no runner of the agent also makes init write nothing, and init names the line to add. If the default agent of `runners.star` is another agent, the line `RUNNER` of the workflow names the first runner of the chosen agent.

With no `--gate`, init runs `make -n check`. If that fails, init writes nothing.

The project file holds `source` (the absolute path of the repository), `base_branch`, `sandbox`, `gate` and `test_report`. `sandbox` is `"on"`, or `"off"` for an agent that runs in its own sandbox only. The flags set the values:

| Flag | Default |
|---|---|
| `--config` | `$BEEHEST_CONFIG`, then `~/.config/beehest` |
| `--agent` | The default agent of `runners.star`, else the one agent CLI on `PATH`. |
| `--model` | `sonnet` for Claude Code. Another agent needs the flag. |
| `--name` | The folder name of the repository. A name uses letters, digits, `-`, `_` and `.`, with no leading dot. |
| `--base-branch` | The local branch that `git symbolic-ref HEAD` names, so a branch with no commit yet counts. A detached HEAD, or a HEAD that names a remote ref, needs the flag. |
| `--gate` | `make check` |
| `--test-report` | `reports/*.xml` |

`init` also writes the editor stubs of the builtins into `stubs/` of the config folder. They are generated: `init` and each start of `beehest run`, `beehest round continue`, `beehest round restart` or `beehest serve` replace a stub that differs from the stubs of the binary, and a hand edit is lost. A `stubs/` folder of an earlier `init` never makes `init` refuse. If the folder cannot be written, `init` exits non-zero and names the files that it already wrote. At an engine start the same failure prints one line to stderr and the run goes on. A config folder under version control shows a diff after an upgrade. `beehest workflow stubs --out <folder>` writes the stubs elsewhere.

`init` checks every target before it writes. If any target exists, it names each one, exits non-zero and writes nothing. It has no flag to replace a file, and a symbolic link at a target counts as a file. A `prompts` folder or a `projects` folder that is a symbolic link is followed, because the user made the link. If a write fails, it names the files that it already wrote and does not remove them. It never changes an existing `runners.star`, makes no commit and stages nothing.

### `beehest check config`

`beehest check config` loads the folder and prints one line for each problem, with the file path. It also runs the workflow check on each workflow file, and reports it together with any adapter problem. It exits 2 when it finds any problem. It also reports a state folder or a temporary folder (`TMPDIR`, else `/tmp`) that lies inside the `source` folder of a project. `beehest check workflow --project <name>` reports the temporary folder in the same way.

For a project with the sandbox on, `beehest check config` also judges the `sandbox_read` paths on this machine with the rules of a step. It exits 2 for a path that stops the step. It prints a line that starts with `warning:` for a path that the agent cannot read, and that line does not change the exit code (see [The paths of `sandbox_read`](sandbox.md#the-paths-of-sandbox_read)).

For a project with credentials, `beehest check config` reads each token file with the rules of the engine start, and drops the token. It refuses a writer project whose `source` is not an https address. It also refuses a writer project with no forge whose writer credential has no `ci_locked = True`. It runs no credential command, because a command can use the network. It makes no call to a forge or a tracker, so it does not check what a token can do: the engine checks that at its start.

### Environment

- `config` is the only package that reads the environment.
- The `BEEHEST_*` variables override the file values.
- `BEEHEST_CONFIG` names the config folder. `BEEHEST_STATE_DIR` names the state folder.
- `BEEHEST_DATABASE_URL` names a Postgres database for the state. Unset, the state is in the SQLite files of the state folder. The variable is an environment variable only, with no config key, so the password is never in a file. A `postgres://` or `postgresql://` address selects Postgres. Any other scheme, or an address that does not parse, is refused. An unreachable server is refused with its host and never its password. No step gets the variable. Postgres 16 is the version that the tests use.
- The role that makes the tables, and that opens the store first after an upgrade, owns the tables of beehest and can create in the database (`CREATE` on the database). A role that only works on an up-to-date store needs `USAGE` on the schemas `beehest` and `dbos`, `SELECT`, `INSERT`, `UPDATE` and `DELETE` on their tables, and `USAGE` on their sequences.
- The state folder must be absolute, owned by the user and mode 0700. On Postgres the engine still makes the state folder, because it holds the files of this machine, such as the engine lock.
- `cmd/beehest` sets `umask 077`.
- `cli.Execute` refuses to start when a `DBOS__*` variable is set.
