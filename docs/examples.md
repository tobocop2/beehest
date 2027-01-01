# Examples

Each folder under `examples/` is a complete workflow. This page lists the settings each one needs.

`examples/remediation` takes issues from beads and GitHub to reviewed pull requests. The `round` entry of the project `vars` sets the round. Set `vars.round.merge` to `True` to let the round land approved pull requests through the merge guards. With the default `False`, the owner merges. Each child run reads its pull request before any agent starts, and the run stops if it is merged, closed, held, a draft, on another base, or its branch is gone. The review loop checks the head before each agent, and it accepts the draft that the run opened itself but stops at any other draft. The batch merge checks the head that the review approved. When the review approves a head and the pull request has unresolved review threads, the run asks which threads the head answers and resolves those, so the merge guard does not hold the pull request for them. The answer is a list of thread ids, separated by spaces. If a word of the answer is no thread id, the run resolves none and says so in its log. No answer in 24 hours resolves none. Set `vars.round.lane_kind` to `papers` or `design` for a lane that changes no source path, and set `vars.round.allow_paths` to the globs it may change: the implement step and each fix step fail when they change any other path. The default `vars.round.lane_kind` is `impl`, which has no path limit. A stop of this kind shows in the result of the run as `stopped`, with the step, the exit code and the reason. The round starts one child run for each ready item and lands the approved heads of a pass with one batch merge: one gate run, the same guards, and a split of the union if the gate is red. An item that stops, or whose head moved since the review, gets its reason as a comment and the hold status, and the other items still land. With `vars.round.merge` set to `False`, the round lands nothing. At the start of each pass, the round merges a moved trunk into the round branch through a sync pull request, with the gate command and a review on the merged head. A conflict that an agent does not resolve, a refusal, a red gate or a review that does not approve ends the pass waiting with its reason, and the owner runs `beehest round continue <base>` (see [the sync step of the round](design/merge.md#the-sync-step-of-the-round)).

`examples/selfdrive` runs one batch of beehest's own issues with the workflow of `examples/remediation`. It holds the project file, a gate that runs only the tests that an item reaches, and an optional tmux view with one window for each open run. The full gate runs once for the batch, and you merge the pull requests. Copy `project.star` and `config/runners.star` to your config folder, and set the build host, the owner and the items there. The README of the folder lists the steps and what the round cannot do yet.

`examples/local` needs no tracker and no forge. The items are in `local.db` (on Postgres, in the schema `beehest`), and the result is a branch in a git repository on this machine. Copy `examples/local/project.star` to `<config folder>/projects/<name>.star`, set `source`, and run:

```bash
beehest item add <name> fix-login --title "Fix the login" --body-file task.md
beehest run fix-login <name> --workflow examples/local/workflow.star
```

If the repository already has a branch with the id of the item, and the run does not start with its commits, the run stops before the first agent step. The message says how to keep those commits and start again. `examples/opencode-local` and `examples/local-model-cli` stop in the same way.

`beehest run` prints a line when the run starts and when each step starts and ends. To see a run later, list the runs, then name one:

```bash
beehest status
beehest status item-fix-login-r1
```

The first command prints one line for each run, starting with the run id. The second prints one line for each step of that run: the name, the start time, the duration, the outcome and the fields that decide the flow. The last line gives the state of the run and, for a failed run, its error. Add `--json` to the second command for one JSON object with the fields `run`, `state`, `error` and `steps`. `beehest run` writes its progress lines to stderr.

`examples/one-item` takes one GitHub issue to a draft pull request that passed the review loop of the library (`review_fix`). The steps are a design, the implementation, a sweep of the own diff, the draft, and the loop: a scoped fix and a scoped review until a candidate, then the gate, a check that no file holds a key, and a full review. The run ends with a comment on the draft, and you review and merge it. If the loop ends with no approval, for example after three rounds, the run fails with the open findings and the pull request stays a draft. Copy `examples/one-item/project.star` to `<config folder>/projects/<name>.star`, set `repo`, `gate` and `test_report`, and run:

```bash
beehest run 12 <name> --workflow examples/one-item/workflow.star
```

To add a rule of your project, write a function that takes the passed gate and returns an empty text or the findings, and add it to `checks`. The function `secrets` in the workflow is one. It runs after the push of the draft, so revoke a key that it finds.

Pick the example by the review that the change needs:

- `examples/local`: a gate, one review and a fix, at most three times. No tracker and no forge.
- `examples/one-item`: the review loop of the library on one item, with a ledger of the findings, a design step for a fix that keeps failing, and checks of your own. It ends in a draft pull request.
- `examples/remediation`: a backlog in rounds, with one run for each item, a round branch, claims, build hosts and the merge guards.

`examples/opencode-local` runs the same steps as `examples/local` with no hosted model account. Each agent step runs OpenCode on `qwen3-coder:30b`, which `lilbee serve` runs on the engine of lilbee, and the item ends in a draft pull request. The agent steps and the gate run in the sandbox, and every agent call names the runner `local`, so a runner of another agent in the file takes no step. Install lilbee and OpenCode, pull the model with `lilbee model pull`, start `lilbee serve`, add the provider block of the README to the OpenCode config of the runner, copy the files of the folder to your config folder, and set `BEEHEST_CONFIG`. The README of the folder lists the steps and the limits.

`examples/local-model-cli` runs one item with the Codex CLI or the Gemini CLI on a local model. lilbee runs the model and LiteLLM stands in front of it. A runner names the address with `base_url` and the variable of the key with `api_key_env`. The README of the folder holds the LiteLLM config, the start commands, the runners and the limits.

`examples/research` answers a question with notes and sources instead of code. It needs no tracker and no forge, and the result is a report file. Set `RESEARCH_TOOLS` to the absolute path of `examples/research/tools` and `RESEARCH_OUT` to the folder for the report.

`examples/incident` is an incident desk. An alert starts a run. An analyst agent proposes one mitigation from a runbook table, and the on-call roles approve it in order, each before a deadline. A safe mitigation runs when someone was paged and nobody answered. A risky one never does. If no page reaches a person, the desk holds the incident. The desk checks the health of the service and restores the earlier state if the check fails. Set `INCIDENT_DIR` to the absolute path of `examples/incident` and `OPS_API` to your ops API.

`examples/research-desk` turns a question into a cited report on a wiki. A planner splits the question into sections, the question run spawns one run for each source, each source run spawns a claims run that reads its page (three levels of runs), and a script tests every quote against the page. A judge agent grades the claims and a person approves the draft before the publish. Set `RESEARCH_DESK_DIR` to the absolute path of the folder, `RESEARCH_HOME` to the folder of the store, `SEARCH_API` to a search server and `WIKI_API` to the page store. The review and the budget pause end with a failed run if nobody answers in time. Run `beehest resume <item>` and then `beehest run` again to continue at the same question.

`examples/ticket-pipeline` loads the support tickets of each day to a warehouse, with an agent that labels the tickets. It covers a backfill of many days in chunks, the retry of one day, a re-run of a range, an idempotent load, a cost budget that waits for a person, and a version change in the middle of a backfill. Set `PIPE_DIR` to the absolute path of the folder and `PIPE_HOME` to the data folder. The folder holds its own README with the engine gaps.

`examples/approvals` is an approval desk. A document needs sign-offs from roles, such as legal, security and product. A person signs each sign-off with an ssh key, and the desk checks the signature. A sign-off binds to one version of the document, and a new version makes the earlier sign-offs stale. The quorum is data: each role has members, a count and a required flag, and `min_roles` sets how many roles must be satisfied. A member can delegate to a person until a time. A run has a deadline, reminders and one extension. Every step is a row in an append-only SQLite ledger, and each row holds the hash of the row before it. `audit.star` checks the chain and the signatures. Set `APPROVALS_DIR` to the absolute path of `examples/approvals` and `NOTIFY_API` to your notifier.

`examples/swarm` runs one backlog with many agents at once. Put one task on each line of the body of the parent item: a priority (`P0` to `P3`), a tab and a title. The parent starts the tasks by priority, no more than the free slots, and lands the pull requests with one `merge` for each priority, `P0` first. A conflict gets a fix run, at most twice, and then a person reads the item. A run that fails or stops puts its item on `hold`, a merge fix puts its task on `hold` too, and the swarm does not land the branch of that task. The swarm lands a branch only when its last commit is the one that the parent knows from a run of the task. A task stops before its agent when its branch on the remote holds commits that the run does not start with. Set `REPO`, `BASE`, `OWNER_LOGIN`, `OWNER_EMAIL` and `SWARM`. Set `agents.max_tree_budget_usd` to cap the spend of the swarm. The folder holds its own README with the engine gaps.

`examples/review-loop` improves one draft with two agents that talk by messages. The author starts the reviewer as a child run and sends it each draft with `send`. The reviewer replies to `"parent"`, and the author waits for the reply with `recv` and a timeout. The loop stops when the reviewer approves, or after three drafts. It needs no tracker, no forge and no settings.

`examples/merge-order` lets two items agree on a merge order. The item that waits runs `waiting.star`: it waits for the message `landed` with `recv`, and merges after it arrives. The dependency runs `dependency.star`: after its own merge, it sends `landed` to `item:<id>` of the waiting item with `send`. Run the waiting item first, and set `WAITER` to its id. Both items are in one project. It needs no tracker, no forge and no settings.

`examples/maintenance` bumps the dependencies of a list of repositories once a week. A scheduler (launchd or cron) starts `scripts/tick.sh`, which skips a repository with nothing new, with the same updates as last week, or with a bump pull request still open, and runs `bump.star` for the others. The workflow updates, runs the gate, lets an agent fix the code for at most two rounds, and opens a draft pull request. If the tests stay red, the run waits for the answer `retry` or `hold`. A weekly report counts every outcome and posts once. Copy the folder to `~/.upkeep`, or set `UPKEEP_HOME`. The README of the folder lists the gaps of the engine.

`examples/lease` deploys to a shared staging area. The run takes the lease `staging` with `lease_take`, deploys and tests, and frees the lease with `lease_release`. A second run of the project waits for the lease.

`examples/queue` runs the open items of a project until no work remains. The parent reads `queue`, starts the ready items in the free slots, and starts the next item when any run ends. A failed item gets a comment and the status `hold`, and the loop goes on after a durable `sleep` of `PAUSE_AFTER_FAILURE` (default `30s`). Set `BASE` to the integration branch, and `OWNER_LOGIN` to your own login: each item reads the forge before its agent starts, and an open pull request by another login holds the item. One login runs one agent step at a time. The pick of a login prefers a login with no agent step running or queued, so the items spread over your logins. The parent run holds no login. With one login, the items run one at a time.
