# Round passes

A round runs as a chain of short passes in place of one long run.

The steps `round_pass` and `next_pass` [serve rounds](../../docs/design/workflow-api.md#the-functions-that-serve-rounds) and can change in any release.

## How it runs

- **The cap for the week.** A round does not start without `max_week_budget_usd` or `allow_uncapped_rounds = True` in `agents()` of `runners.star`.
- **One pass, one run.** Pass n of round k of a base runs under the fixed id `round-<base>-r<k>-p<n>`. The run of the round item `round/<base>` is pass 0.
- **The carried state.** `round_pass` reads the round, the pass `number` and the loop state that the pass before it carried: `held`, `seen`, `acked` and `posted`.
- **The open runs.** `round_pass` also gives the open runs of the round as `runs`. `gather` waits for them, also when an earlier pass spawned them.
- **The next pass.** `next_pass` records the next pass with the state that it carries. The engine starts that pass when this run ends. A replay or a second start of the same id starts no second run.
- **The end.** A pass that does not call `next_pass` ends the chain. `beehest round close <base>` marks a running pass cancelled.

## Files

- `workflow.star`: the round (`main`). It runs three passes after the run of the round item.
- `project.star`: the project file to copy to `projects/<name>.star`.
