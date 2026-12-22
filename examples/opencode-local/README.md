# OpenCode on a local model

This example runs beehest on one machine with no hosted model account. Each agent step runs OpenCode, and OpenCode talks to a local model that lilbee serves from Ollama.

Model: ollama/qwen3-coder:30b

The model is an example. The section "Use another model" lists what to change.

## Memory

Ollama used 20 GB for the model at a context of 32768 tokens. The tests ran on a Mac with 36 GB, where the lowest free memory was 21% in the five-run task. A machine with less memory is not tested.

## What was measured

The measurements ran on a Mac with an M3 Pro and 36 GB of memory, with lilbee 0.6.90b694 and OpenCode 2.5.1.

- A task of four tool calls (read a file, edit it, run a command, write a verdict file) passed in 4 of 5 runs. In the failed run the model wrote a tool call as plain text, so no tool ran.
- Whole items of this workflow ran with the sandbox on, on a repository with one small bug and the gate `make check`.
- With the files of this folder, 2 of 3 items ended in a draft pull request, and beehest made each commit. In the third item, the model repeated one command in a review until the time limit of the test stopped the item.
- **A person or a stronger model must judge the reviews of this model.** In the same 3 items, 3 of 5 reviews asked for changes to a correct commit.
- In those items, plan took 44 to 77 seconds, implement 64 to 76 seconds, review 87 to 137 seconds and fix 87 to 92 seconds.
- A review step has no tool that edits files. beehest tells the model to write the verdict file with a shell command.
- In earlier runs, with a review step that could use the edit tool, one item read 303,000 to 322,000 input tokens in all its steps, and wrote 5,000 to 5,500.
- With prompts that tell the model to run `git commit`, 1 of 3 items made a commit. In the others the gate refused the tree.
- Free memory stayed at 28% or more, with a test binary running beside the model.

On the test machine, Ollama served the model with a context of 32768 tokens. In traced test runs, no turn of an implement step held more than about 9,100 tokens. A step that reads many files can fill the context. The config below tells OpenCode the limit, so that it compacts the session before that. No step that large ran.

## What the example holds

- `workflow.star` plans, implements, runs the gate, reviews and fixes (up to three passes), pushes the branch and opens a draft pull request.
- beehest writes the commits of the branch, as `beehest@localhost`. A person merges the pull request: do not add a `merge` step, because the merge and the hand-off of beehest refuse a pull request with such a commit.
- `project.star` is the project file. The items are GitHub issues. The agent steps and the gate run in the sandbox.
- `config/runners.star` declares one OpenCode runner named `local`, and a price of 0 for the local model.
- `prompts/` holds the prompt of each agent step.

Every agent call names `runner = "local"`. OpenCode reports no usage, so the pool never picks it. A call with no runner stops with the pool refusal.

## Steps

1. Install Ollama, lilbee 0.6.90b694 and OpenCode. Other lilbee releases can differ in the commands and the model ids below. This example needs OpenCode 2.x (from 2.0.0 up to but not including 3.0.0), because its steps run in the sandbox. OpenCode 1.x in the sandbox cannot reach a model server on this machine: the step stops with `EPERM: Was there a typo in the url or port?`. Whole items were measured with 2.5.1.
2. Set the context of Ollama to 32768 tokens. In the Ollama app, use the context length slider in the settings. For a server that you start yourself, run `OLLAMA_CONTEXT_LENGTH=32768 ollama serve`. Without this step, [the default of Ollama](https://docs.ollama.com/context-length) depends on the graphics memory and can be 4096 tokens, which is less than the first request of OpenCode.
3. Pull and load the model: `ollama pull qwen3-coder:30b`, then `ollama run qwen3-coder:30b hello`. Run `ollama ps` and make sure that the `CONTEXT` column shows 32768.
4. Start the server and leave it running: `LILBEE_CHAT_MODEL=ollama/qwen3-coder:30b lilbee serve --port 8080`. The server answers a chat request only for the configured chat model.
5. Run `lilbee token`. Add this block to `~/.local/share/opencode/opencode.json`, with that token as `apiKey`. The folder `~/.local/share` is the `config_dir` of the runner, and a confined step reads no other OpenCode config:

   ```json
   {
     "provider": {"lilbee": {"npm": "@ai-sdk/openai-compatible", "name": "lilbee",
       "options": {"baseURL": "http://127.0.0.1:8080/v1", "apiKey": "<token>"},
       "models": {"ollama/qwen3-coder:30b": {"name": "ollama/qwen3-coder:30b", "tool_call": true,
         "limit": {"context": 32768, "output": 8192}}}}}
   }
   ```

   Do not use the block of `lilbee agent-config opencode` for this model: it names the model by another id and sets no context limit.
6. Make the config folder. Copy `config/runners.star` to `<config folder>/runners.star`, and copy `project.star` to `<config folder>/projects/<name>.star`. Set `repo` in the project. Set `BEEHEST_CONFIG` to the config folder. The pull request targets `main`. If the `base_branch` of the project is another branch, set `BASE` to it.
7. Check the files: `beehest check workflow workflow.star`, then `beehest check config`.
8. File an issue in the repository, then run it: `beehest run <item> <name> --workflow workflow.star`.

To free the memory, stop `lilbee serve` and run `ollama stop qwen3-coder:30b`.

## Use another model

Pick a model that can call tools, then change these places together:

- the `MODEL` line of `workflow.star`, as `lilbee/<model id>`
- the `price` line of `config/runners.star`, with the same value as `MODEL`; copy the file to your config folder again
- the `Model:` line of this file
- the `ollama pull` and `ollama run` commands of step 3, and `LILBEE_CHAT_MODEL` in step 4
- the two model ids and the `limit` in the block of step 5; set `context` to the value that `ollama ps` shows

## Limits

The agent steps and the gate run in the sandbox. A step reaches the model server on the loopback address, so no agent call names a host in `network`. A gate that downloads modules needs `gate_network` in the project file.

For a confined step, beehest copies `<config_dir>/opencode/opencode.json` into the run. If you change the `config_dir` of the runner, move the block with it. A confined step also needs `user.name` and `user.email` in your git config.

A confined step cannot run a program in your home folder. Install the tools of your project outside it, or name their folders in `sandbox_read`. On the test Mac, `make` did not run inside an agent step, because the sandbox closed the Xcode folder. The gate ran `make check`.

The token in `opencode.json` is plain text. It is valid for a loopback server and changes when the server starts again. Put the new token in the block after each restart.

The guide uses `lilbee serve` and not `lilbee launch opencode`. The launcher starts a server only for its own session, and a beehest step does not get its token.

The runner has no usage window, so the example sets no `pool()` caps. Keep `concurrency` at its default `static`: the adaptive mode never raises the limit for a runner with unknown usage.
