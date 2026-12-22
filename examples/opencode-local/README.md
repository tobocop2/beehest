# OpenCode on a local model

This example runs beehest on one machine with no hosted model account. Each agent step runs OpenCode, and OpenCode talks to a local model that lilbee serves from Ollama.

Model: ollama/qwen3-coder:30b

The model is an example. The section "Use another model" lists what to change.

## Memory

Ollama used 20 GB for the model at a context of 32768 tokens. The tests ran on a Mac with 36 GB, where the lowest free memory was 21% in the five-run task. A machine with less memory is not tested.

## What was measured

The measurements ran on a Mac with an M3 Pro and 36 GB of memory, with lilbee 0.6.90b694 and OpenCode 2.5.1.

- A task of four tool calls (read a file, edit it, run a command, write a verdict file) passed in 4 of 5 runs. In the failed run the model wrote a tool call as plain text, so no tool ran.
- One review step of beehest ran under the macOS sandbox and found the planted bug. It took 57 seconds.
- Free memory stayed at 29% or more during that step, with a test binary running beside it.
- The plan, implement and fix steps of this workflow did not run on this model.

On the test machine, Ollama served the model with a context of 32768 tokens. The first request of OpenCode holds about 5,200 tokens. A step that reads many files can fill the rest. The config below tells OpenCode the limit, so that it compacts the session before that. No step that large ran.

## What the example holds

- `workflow.star` plans, implements, runs the gate, reviews and fixes (up to three passes), pushes the branch and opens a draft pull request.
- `project.star` is the project file. The items are GitHub issues, and the sandbox is off.
- `config/runners.star` declares one OpenCode runner named `local`, and a price of 0 for the local model.
- `prompts/` holds the prompt of each agent step.

Every agent call names `runner = "local"`. OpenCode reports no usage, so the pool never picks it. A call with no runner stops with the pool refusal.

## Steps

1. Install Ollama, lilbee 0.6.90b694 and OpenCode. Other lilbee releases can differ in the commands and the model ids below. The adapter supports OpenCode from 1.19.5 up to but not including 3.0.0.
2. Set the context of Ollama to 32768 tokens. In the Ollama app, use the context length slider in the settings. For a server that you start yourself, run `OLLAMA_CONTEXT_LENGTH=32768 ollama serve`. Without this step, [the default of Ollama](https://docs.ollama.com/context-length) depends on the graphics memory and can be 4096 tokens, which is less than the first request of OpenCode.
3. Pull and load the model: `ollama pull qwen3-coder:30b`, then `ollama run qwen3-coder:30b hello`. Run `ollama ps` and make sure that the `CONTEXT` column shows 32768.
4. Start the server and leave it running: `LILBEE_CHAT_MODEL=ollama/qwen3-coder:30b lilbee serve --port 8080`. The server answers a chat request only for the configured chat model.
5. Run `lilbee token`. Add this block to `~/.config/opencode/opencode.json`, with that token as `apiKey`:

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

The project sets `sandbox = "off"`, so the steps run with the rights of your user: use a repository that you trust.

Only one review step ran confined. For a confined step, beehest copies `<config_dir>/opencode/opencode.json` into the run, so put the block in that file under the `config_dir` of the runner. A confined step also needs `user.name` and `user.email` in your git config.

The token in `opencode.json` is plain text. It is valid for a loopback server and changes when the server starts again. Put the new token in the block after each restart.

The guide uses `lilbee serve` and not `lilbee launch opencode`. The launcher starts a server only for its own session, and a beehest step does not get its token.

The runner has no usage window, so the example sets no `pool()` caps. Keep `concurrency` at its default `static`: the adaptive mode never raises the limit for a runner with unknown usage.
