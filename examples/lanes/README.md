# Lanes

One coordinator reads a small queue and runs each item as its own child run. At most four runs are open at once. Each run implements one item, tests it on a host slot, and ends with an independent review at the pinned head.

## The model and the feature that implements it

- **Coordinator.** `main` reads the queue from the body of the parent item. Each line is a number, a tab and a slug. It starts the child runs with `spawn` and waits for any run to end with `first_of`. The next pass fills the free lane.
- **At most 4 lanes.** `LANE_CAP` limits the runs that `main` keeps open. `agents(max_concurrent = 4)` in `config/runners.star` limits the agent processes of the engine to the same number. The remediation example sets the same limit with `lane_cap`.
- **Run names.** The key of each child item is its kind, its number and its slug, such as `implement-4549-word-list-columns` and `review-4549-word-list-columns`. The engine joins the key to the run id, so each lane has a readable id.
- **Hand-off at 70 percent.** The implement step has `max_context_percent = 70`. When it stops with the stop reason `context`, `handoff_agent` of the library starts a fresh step. The stopped session says a note as its last message (`prompts/handoff.md`), and the fresh step gets the note as the input `handoff`. This happens at most twice. After that, the item goes on hold and asks the owner.
- **Host slot.** The test job is `command(host = "build", slots = "test")`. `project.star` declares `build` as an `ssh` host at `localhost` with `slots = {"test": 1}`, so one test job runs at a time, whatever the number of lanes.
- **Independent review.** The review is a separate run with its own item. The body of the item is the head that the implement run made, and the step has `pin` set to it and `edits = False`. If the head moves, the step refuses. Set `REVIEW_RUNNER=claude-b` to make the review use another login than the pool pick of the implement step. Without it, the pool chooses.

## Files

- `workflow.star`: the coordinator (`main`) and the two child entries, `implement` and `review`.
- `project.star`: the project file to copy to `projects/<name>.star`.
- `config/runners.star`: the concurrency cap and two logins.
- `prompts/`: the prompts of the implement step, the review step and the hand-off note.
- `lanes_test.go`: loads the config and runs the entries over fakes.

## Run it

```bash
printf '4549\tword-list-columns\n4550\tlegend-order\n' > queue.txt
beehest item add lanes round-1 --title "Lanes" --body-file queue.txt
beehest run round-1 lanes --workflow examples/lanes/workflow.star
```

## Read the spend of each run

```bash
beehest status
beehest status <run id> --json
```

The first command lists each run with its id. The second shows each step of one run, with its cost and its stop reason. The step names `implement`, `implement-1` and `implement-2` are the original step and its two replacements. Add the costs of the steps of one run to read its spend.

## What the engine cannot do yet

- **Readable tmux windows.** An agent step does not run in a window that has the name of its lane. You read a lane with `beehest status`, not by attaching to it.
- **Cost for each host.** The spend is by run and by step. No command adds the cost of the jobs of one host.
- **The review login is a request.** `REVIEW_RUNNER` names a login. The engine does not check that it differs from the login of the implement step.
