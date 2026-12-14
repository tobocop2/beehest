# Remediation on small local models

This example runs the remediation method on one machine with no hosted model account. Each agent step runs OpenCode on a model that lilbee serves. The project file targets beehest itself (`tobocop2/beehest`, Go).

Writer: Qwen3.6-35B-A3B

Reviewer: GLM-4.7-Flash

The two models are of two families, so no model reviews its own work. The models were chosen by size and family. They have not run this workflow end to end.

## The round

1. The plan step writes one acceptance test and a short plan. It may change test files only. It says `ok` or `too-big`. A `too-big` item goes on hold.
2. The step `red-at-base` runs that test on the build host. The plan changed test files only, so its head is the base plus the test. A test that passes there goes on hold.
3. When the round keeps a ledger, `remedy admit impl` runs before the implement step, as in `examples/remediation`.
4. The implement step gets the item, the plan and what `lilbee_search` finds.
5. The gate runs, then mutation on the changed lines. A failure goes to a fix.
6. A command lists the callers of each changed Go function. More than 12 callers put the item on hold.
7. The reviewer runs narrow passes, pinned to the head that the gate saw. Each pass asks one question and gives `yes` or `no` with a file and a line. The passes are `test-truth`, `scope`, `general`, `conventions` and one `caller` pass for each caller.
8. A fix step starts in a fresh context with the open findings only. After 3 fix rounds, the item goes on hold.
9. An approved head is pushed, and the engine opens a draft pull request.

A hold asks the owner `stop` or `go on`. After `go on` at the last hold, the engine pushes the head as a draft and lists the open findings in the body.

## The tools

| Tool | Role |
| --- | --- |
| lilbee | Serves the two chat models over an OpenAI-compatible API. Gives the agents the search tool `lilbee_search` over MCP. |
| OpenCode | Runs each agent step. The adapter supports OpenCode from 1.19.5 up to but not including 3.0.0. |
| gopls | Lists the callers of each changed Go function, with file, line and body, as JSON. The step runs on the build host. |
| `remedy` | Runs the admission check (`remedy admit impl`) when `vars.round.ledger_dir` is set. |
| `scripts/mutation-pr.sh` | Runs mutation on the changed lines, on the build host. |
| `make check` | The gate of the project, with the secret scan. |

## Open issues

- #1683: the caller step. The workflow calls the placeholder command `go-callers`, marked `TODO(#1683)`. Until the issue lands, the step fails and the item goes on hold.
- #1684: OpenCode under the sandbox. The project sets `sandbox = "on"`. No real local model has run an OpenCode step under the sandbox yet. If a step cannot reach lilbee or its MCP server, this issue tracks the fix.
- tobocop2/lilbee#2207: two chat models from one lilbee server. Today one `lilbee serve` answers for one chat model only. Until the issue lands, run two servers, one for each model, and give each one its own runner.

## Steps

1. Install lilbee and OpenCode.
2. Pull one GGUF file of each model with `lilbee model pull <org>/<repo>/<file>.gguf`. Name the file: lilbee refuses a bare model name.
3. Index a clone of the repository, so that `lilbee_search` finds its code: `lilbee add <folder of the clone>`.
4. Start the writer server: `LILBEE_CHAT_MODEL=<writer file> lilbee serve --port 8080`.
5. Start the reviewer server: `LILBEE_CHAT_MODEL=<reviewer file> lilbee serve --port 8081`. The machine must hold both models in memory.
6. Make the runner folders `~/.local/share/beehest-writer/opencode` and `~/.local/share/beehest-reviewer/opencode`.
7. Run `lilbee agent-config opencode` against each server. Write the block of the writer server to `beehest-writer/opencode/opencode.json`, and the block of the reviewer server to `beehest-reviewer/opencode/opencode.json`. A step in the sandbox reads this file from the folder of its runner.
8. Check the model ids. The id is `lilbee/` and the key under `provider.lilbee.models` in the block. If a key differs from the `Writer:` or `Reviewer:` line, change `WRITER` or `REVIEWER` in `workflow.star` and the line here together.
9. Copy `config/runners.star` to `<config folder>/runners.star`. Copy `project.star` to `<config folder>/projects/beehest.star`. Set `build_host` to the ssh alias of your build machine.
10. Build `remedy` with `make remedy`, and put the `bin` folder of the checkout first on the `PATH` of beehest. The beehest release does not hold `remedy`. This step is needed only when `vars.round.ledger_dir` is set.
11. Check the files: `beehest check workflow workflow.star`, then `beehest check config`.
12. Run an issue: `beehest run <issue number> beehest --workflow workflow.star`.

## Move a step to a cloud model

Set `vars.round.steps` in the project file. Each entry names a step (`plan`, `implement`, `fix` or `review`) and gives `model`, `runner` and `family`. An empty runner lets the pool pick a Claude Code login. For example, `{"review": {"model": "opus", "runner": "", "family": "claude"}}` moves the review to Claude.

The review step may not share a family with the plan, implement or fix step. The workflow refuses such a project before any agent starts.

## Settings

- `vars.mutation_command`: the mutation command. Required.
- `vars.round.conventions`: at most 10 rules for the `conventions` pass. Write each rule as a yes or no question. An empty list skips the pass.
- `vars.round.ledger_dir`, `acceptance` and `base_result`: the admission check, as in `examples/remediation`. An empty `ledger_dir` skips it.

## Limits

- `lilbee agent-config opencode` writes the session token of a server into `opencode.json` as plain text. After a restart of a server, write the new block again.
- The index of lilbee holds the code of the clone that you added. It does not see the changes of the item. Run `lilbee add <folder> --force` after the base moves.
- The runners have no usage window, so the example sets no `pool()` caps.
