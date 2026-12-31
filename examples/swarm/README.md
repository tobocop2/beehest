# Swarm

A swarm runs one backlog with many agents at once. Each line of the parent item becomes a task item. The parent starts the tasks by priority, no more than the free slots. It lands the finished pull requests with a merge queue that takes the highest priority first.

## How it runs

- **Backlog.** Each line of the body of the parent item is a priority (`P0` to `P3`), a tab, a title, and optionally a tab and a body. A bad line refuses the whole backlog.
- **Priority at the door.** The parent calls `queue`, sorts the ready items by priority, and calls `spawn` for no more than `queue.free` items. `agents(max_concurrent)` in `runners.star` sets the slots. If a run ended and the parent has not gathered it, nothing starts in that pass. The parent gathers the run first. If a waiting pull request has a higher priority than the first ready item, the parent lands it at once, even if the batch is not full and other agents run. So a fix item that the landing files starts before any task of lower priority.
- **Merge queue.** Finished tasks wait until `BATCH` pull requests are ready or no agent runs, or until a waiting pull request outranks the ready items. Then one `merge` runs for each priority, `P0` first, so a high priority lands before a low one and one gate run covers each union.
- **Deferred landing.** If the forge defers a pull request in an early landing, the parent does not land it early again. The next regular landing (full batch or no agent runs) tries it again.
- **Conflicts.** A pull request that conflicts gets a fix item, at most twice. The fix agent merges the base into the branch and pushes it. After two tries, or for any other reason, the item gets a comment and the status `hold`.
- **Hold.** A run that fails or stops gets a comment with the reason and the status `hold`. The parent does not land its branch, and the other tasks go on. A merge fix that fails or stops also puts its task on `hold`. A task that is on `hold` when its run begins stops at once. If a person removes the hold of a stopped task while the swarm runs, and the cause of the stop is gone, the task starts again. A failed task does not start again in this swarm. If the swarm ended, put the task in a new backlog.
- **A branch with other commits.** Before its agent, a task reads the branch that has its id on the remote. If that branch holds commits that the run does not start with, the task stops, because git would refuse the push of the agent. The comment names the last commit and the pull request on the branch. To start the task again, keep those commits under another name, close the pull request, delete the branch, and remove the hold. A run that starts with the commits goes on, such as a new attempt on the host that made them. A run on another host stops on the commits of an earlier attempt, and so does a new run after a merge fix pushed to the branch.
- **Only a known commit lands.** The parent takes a branch only when its last commit is the one that the run made, or the one that a merge fix started from and left in place. Else the task gets a comment and the status `hold`, and nothing of it lands: another person pushed to the branch, or the agent did not push its last commit. A merge fix starts from the commit that the parent read, and not from the branch. `merge` refuses a branch that moved after that read. The prompts tell the agent to stop when git refuses its push. An agent that merges the branch anyway makes those commits part of its own work, and the swarm lands them.
- **Work of the swarm that goes on hold.** If beehest stops after a merge fix pushed its commit and before the step is recorded, the fix can run again and make a second commit. The task then goes on `hold`, although the branch holds only work of the swarm, and a person lands it by hand. A prompt that asks for `commit_subject` makes the engine commit after the push of the agent. That commit is not on the branch, so the task goes on `hold`. The prompts of this example do not ask for it.
- **A merge fix on hold.** If a merge fix stopped on its hold and a person removes that hold while the swarm runs, the fix starts again and the task can land, also when the task keeps its own hold. The comment that says `Not landed` stays on the task.
- **Limits.** The setting `agents.max_tree_budget_usd` caps the dollars of the whole swarm. At the cap, the engine holds each agent step that has not started, so the swarm waits until you raise the cap and restart beehest. A file `$HOME/.swarm/<swarm>/STOP` stops new runs. `DEADLINE_MIN` stops new runs after that many minutes. `STOP` and `DEADLINE_MIN` never stop a run that already started. The cap never stops an agent step that already started.

## Files

- `workflow.star`: the parent and the two child entries, `task` and `resolve`.
- `project.star`: the project file to copy to `projects/<name>.star`. The tracker must accept new items. The forge is required.
- `prompts/task.md`, `prompts/resolve.md`: the prompts of the two entries.

## Variables

`REPO`, `BASE`, `OWNER_LOGIN`, `OWNER_EMAIL`, `SWARM` (the id of the parent item). Optional: `REMOTE` (the default is the GitHub address of `REPO`, so a private repository needs credentials for `git ls-remote`), `DEADLINE_MIN`, `BATCH`.

## Credentials and the base

`project.star` has no `credentials` key, so `merge` keeps the guards of a project with no writer. The base needs no ruleset. If the base requires `beehest/gate` or `beehest/review`, `merge` refuses and says that the project needs credentials.

When the project gets a `credentials` entry for the `writer` role, `merge` refuses unless the base requires a pull request and the statuses `beehest/gate` and `beehest/review`. Post the ruleset first (docs/design/trust.md, section "The ruleset"). The ruleset file names `integration/**`, so change its branch pattern to the value of `BASE`. A later change will remove the no-credentials path, and this example then needs both the key and the ruleset.

## Engine gaps

Each gap is true on main now.

- **The clock is text.** `now()` returns an RFC 3339 string. The deadline parses it in Starlark.
- **One priority for each call.** `merge` folds its members in the order of the item id, so priority needs one call for each tier.
- **An item has no priority.** `item_create` takes no severity or priority argument, and `queue` sorts rows by severity. The example keeps the priority of each item in its own map and sorts the ready items itself.
- **The branch read is a command.** The parent has no worktree, so it reads the branch of a task with `git ls-remote` in a `command` step. A read that fails runs again up to four times, after waits of 2, 4, 8 and 16 seconds. A read that finds no branch is an answer and runs once. If all five reads fail, the run fails and names the remote and the branch. A `beehest resume` can give the recorded failure again. When the remote is back, run `beehest fork <run id> --from '<step>'`, then `beehest run <item> <project>`. The step is the branch read as `beehest status` shows it.
