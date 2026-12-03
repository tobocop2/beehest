# OpenCode on a local model

This example runs beehest on one machine with no hosted model account. Each agent step runs OpenCode, and OpenCode talks to a local model that lilbee serves.

Model: Gpt-Oss-20B

The model was chosen by size, not by a measurement. It has not run this workflow end to end. If it fails a step, change the `MODEL` line of `workflow.star` and this line together.

## What the example holds

- `workflow.star` plans, implements, runs the gate, reviews and fixes (up to three passes), pushes the branch and opens a draft pull request.
- `project.star` is the project file. The items are GitHub issues, and the sandbox is off.
- `config/runners.star` declares one OpenCode runner named `local`.
- `prompts/` holds the prompt of each agent step.

Every agent call names `runner = "local"`. OpenCode reports no usage, so the pool never picks it. A call with no runner stops with the pool refusal.

## Steps

1. Install lilbee 0.6.90b693 and OpenCode. Other lilbee releases can differ in the commands and the model ids below. The adapter supports OpenCode from 1.19.5 up to but not including 3.0.0.
2. Pull the model: `lilbee model pull unsloth/gpt-oss-20b-GGUF/gpt-oss-20b-Q4_K_M.gguf`. Name the one file: lilbee refuses a bare model name, and a repository name leaves the model id unknown. Run `lilbee model list` to see the installed model. The agent needs a context window of at least 64K tokens, so use a machine with enough memory or GPU.
3. Start the server and leave it running: `LILBEE_CHAT_MODEL=unsloth/gpt-oss-20b-GGUF/gpt-oss-20b-Q4_K_M.gguf lilbee serve --port 8080`. The server answers a chat request only for the configured chat model, and a pull does not set it. A request for another installed model gets a refusal.
4. Run `lilbee agent-config opencode`. Merge the block it prints into `~/.config/opencode/opencode.json`. The model id is the key under `provider.lilbee.models` in that block. `MODEL` in `workflow.star` is `lilbee/` and that key. For this model the key is `Gpt-Oss-20B`. If the block shows another key, change `MODEL` and the `Model:` line together. The block lists every installed chat model: copy the key of the model from step 2.
5. Make the config folder. Copy `config/runners.star` to `<config folder>/runners.star`, and copy `project.star` to `<config folder>/projects/<name>.star`. Set `repo` in the project. Set `BEEHEST_CONFIG` to the config folder. The pull request targets `main`. If the `base_branch` of the project is another branch, set `BASE` to it.
6. Check the files: `beehest check workflow workflow.star`, then `beehest check config`.
7. File an issue in the repository, then run it: `beehest run <item> <name> --workflow workflow.star`.

## Limits

The project sets `sandbox = "off"`, so the steps run with the rights of your user: use a repository that you trust. A confined OpenCode step can now reach the provider of its runner, because the runner folder can hold an `opencode/opencode.json` that beehest copies into the run. Turning the sandbox on is therefore possible, but this example has not tried it.

`lilbee agent-config opencode` writes the session token of the server into `opencode.json` as plain text. The token is valid for a loopback server and ends when the server stops. Run `lilbee serve` again and merge the new block after each restart.

The guide uses `lilbee serve` and not `lilbee launch opencode`. The launcher starts a server only for its own session, and a beehest step does not get its token.

The runner has no usage window, so the example sets no `pool()` caps. Keep `concurrency` at its default `static`: the adaptive mode never raises the limit for a runner with unknown usage.
