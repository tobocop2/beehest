# Beehest works on its own queue

This folder runs one batch of beehest's own issues with `examples/remediation/workflow.star`. It holds no workflow file: the remediation workflow runs as it is, and this folder gives it the project.

## What the folder holds

- `project.star`: the gates, the build host, the rules for the agents and the items of the round.
- `config/runners.star`: the agent login and the limits.
- `scripts/item-gate.sh`: the gate of one item. It runs the checks of the whole module, the tests that the change reaches and the tests of the scan list. The checks of the whole module run first. When one of them is red, the other checks still run, no test starts, and the gate names the steps that did not run. A red test step lets the later steps run. A change of Go code, of a file that the program embeds or of an example runs all tests of `cmd/beehest`. A test skips when the build host has no tool for it. The gate names each skipped test, and its last line counts them. When it runs tests by name for a change and all of them skip, the gate is red.
- `scripts/scan-tests.tsv`: the scan list. Its tests read the source, the documents or a golden list, so a change in one package can make a test of another package red.
- `scripts/tmux-view.sh`: optional. A tmux session with one window for each open item run. Nothing in the round uses it.

## What a round does

1. It reads the issues in `vars.round.items` and starts at most `lane_cap` runs. Each item gets its own agent, worktree, branch and draft pull request.
2. The agent writes a failing test and the fix. The item gate and the mutation run judge the head on the build host.
3. A fresh agent reviews the exact head. Findings go back to a fix. After three fix rounds, a fresh agent on a stronger model takes over.
4. The approved heads are joined, and `make check` runs once on the union. A red union is split in half to find the item.
5. The round marks the green pull requests ready and waits. You merge them into the branch of the round. An issue closes at that merge, before its change is on `main`.
6. The round keeps one pull request from its branch into `main`. CI runs there.

A question for you stops one item, and the other items go on. A restart of the engine continues each run at its last recorded step.

## Before the first round

You need one machine for the engine and one Linux machine for the gates.

On the build host:

- Prepare it as `docs/design/hosts.md` says for the `ssh` provider. Install the tools of `make setup`, and `jq`.
- Put the folders of `go`, `jq` and these tools in `_TOOLS` of the project file. A job does not read your login profile.
- Run `loginctl enable-linger` for the user of the jobs. Without it, a job ends when the last login ends.

On the engine machine:

1. Run `make build remedy`, and put `bin` on the `PATH` of the engine, with `go`, `git`, `gh`, `jq` and the agent CLI.
2. Log in to the agent CLI and to `gh`. Install your review skill.
3. Copy `config/runners.star` to `<config folder>/runners.star`, and copy `project.star` to `<config folder>/projects/beehest.star`.
4. In the copy, set `vars.review_skill` to the name of your review skill. Also set `build_host`, the `address` in `ssh(...)`, `_TOOLS`, `owner`, `owner_email`, and `config_dir` of the runner. Set the `ssh` keys `user`, `port` and `identity` if your ssh config does not hold them. Keep these names out of the repository.
5. Create the branch of `vars.round.base` from a commit that holds this folder. The item gate runs the script from the head of the item.

## Check, then run

```bash
beehest check config
beehest check workflow --dry-run --dry-run-pass 1 --project beehest --item round/integration/self-1 examples/remediation/workflow.star
beehest serve
beehest run round/integration/self-1 beehest --workflow examples/remediation/workflow.star
```

To watch an agent, run `beehest status <run> --follow`. It shows the text and the tool calls of each step. To talk to the agent, type a line there and press Enter, or run `beehest say <item> <text>` in another terminal. A review step takes no message. A message answers no question: `beehest answer` does that.

To stop, end `beehest serve`. To give the items back, run `beehest round close integration/self-1`.

## The limits

- **`GO_TEST_TIMEOUT` is 180 minutes for `make check`,** and `stale_minutes` is 200. Both are estimates for a host with four cores. Time `make check` once on your host, then set both. Keep `stale_minutes` above `GO_TEST_TIMEOUT`: a test run prints its log when it ends, and the host stops a job whose log does not grow.
- **One agent step has at most 1000 turns.** A step that reaches the cap stops its item. The other items go on.
- **One agent step spends at most 50 dollars.** A step that reaches the cap stops its item. A step that a crash or a stop of beehest ends counts at 50 dollars, because its real cost is not known. A step that the context cap ends counts the cost that Claude Code writes after the stop. A Claude Code before 2.1.346 writes none, and the step then counts at 50 dollars. Raise `max_budget_usd` to change it.
- **One item spends at most 200 dollars,** counted at the prices of the API, also with a subscription. At the cap the item waits. Four steps that count at 50 dollars each reach the cap, whatever they really spent. To go on, raise `max_run_budget_usd` and start `beehest serve` again.
- **The week cap is 1000 dollars for all items together,** counted at the prices of the API, also with a subscription. At the cap each new agent step waits. A round does not start without this cap. To go on, raise `max_week_budget_usd` and start `beehest serve` again.
- **The round reads the queue again after four hours,** or when a run ends.
- **A step that hangs has no time limit.** Its output does not grow in `beehest status <run> --follow`. Run `beehest cancel <item>`.

## The tmux view (optional)

You do not need tmux to run a round. Skip this part, and use `beehest status` and `beehest status <run> --follow`.

```bash
BEEHEST_VIEW_REPO=<owner/name> sh examples/selfdrive/scripts/tmux-view.sh start
tmux attach -t beehest
```

From another machine, run `ssh -t <engine machine> tmux attach -t beehest`.

- **One window for each open item run**, with a name such as `Fix 1722 <title>`. The name starts with `Review` while the review step runs.
- **The command of a window is `beehest status <run> --follow`.** It shows the text and the tool calls of each agent step. The output of a gate or a command shows when the step ends.
- **The overview window** shows the open runs, the load and the job slots of each host, and each question with the command that answers it.
- **A window stays 15 minutes after its run ends.** Set `BEEHEST_VIEW_KEEP_SECONDS` for another time.
- **The round does not need the view.** You can close a window or stop tmux at any time. Run `start` again, and the windows come back from the recorded state.

## What it cannot do yet

- **A review has no run of its own.** It is a step in the run of its item, so it shares the window of the item.
- **The engine machine cannot build when it is a Mac.** An `ssh` build host needs Linux with systemd, and a project with `build_host = "local"` cannot run the mutation step.
- **All hosts of one round are alike.** The hosts in `build_host` share one architecture. No key gives a host a priority, sets a floor on free memory, or puts jobs in a systemd slice.
- **The batch gate runs whole on one host.** It cannot run in parts on several hosts.
- **No design run comes before an item.** The plan step writes a plan, and the design step starts after repeated fixes.
- **The round does not merge its own work.** That needs the approval of a second account, so `hand_off` is on.
- **The scan list is made by hand.** Add a row for each new test that reads the source of other packages. A test fails when a row names a test that is gone, but nothing finds a test that is missing from the list.
- **A head can change `scripts/`,** the item gate included, because `gate_program` is off for the first items. Read those files in the review.
