# OpenCode on a local model

This example runs beehest on one machine with no hosted model account. Each agent step runs OpenCode, and OpenCode talks to a local model that [lilbee](https://github.com/tobocop2/lilbee) runs on its own engine. Ollama is not needed; the section "Serve the model from Ollama" shows how to use it.

Model: unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF/Qwen3-Coder-30B-A3B-Instruct-Q4_K_M.gguf

The model is an example. The section "Use another model" lists what to change.

## Memory

The model file is 18.6 GB. On a Mac with 36 GB, the lowest free memory was 33% in the five-run task and a whole item. The memory with a large job beside the model, such as a test suite, is not measured. A machine with less memory is not tested.

## What was measured

The measurements ran on a Mac with an M3 Pro and 36 GB of memory, with lilbee 0.6.90b694 and OpenCode 2.5.1. The model ran on the engine of lilbee, pulled into an empty model folder, with the steps below.

- A task of four tool calls (read a file, edit it, run a command, write a verdict file) passed in 5 of 5 runs.
- One whole item of this workflow ran with the sandbox on, on a repository with one small bug and the gate `make check`. It ended in a draft pull request, and beehest made the commit.
- **A person or a stronger model must judge the reviews of this model.** In a review-only test with the Ollama `qwen3-coder:30b` file on the engine of lilbee, which is not the model file of the steps below, all verdicts were right on 5 correct and 5 wrong changes. In 3 whole items with the model served by Ollama, 3 of 5 reviews asked for changes to a correct commit.
- The model file of the steps below did 2 reviews of a real change of about 170 lines, with a prompt that says "Review the last commit against the task below" and does not name the diff. In both, the model did not read the diff. It asked for changes to the correct commit. For the same commit with one planted mistake, it also asked for changes, but it did not name the mistake. The prompt of this example now names the range and the `git diff` command. That prompt is not measured with this model.
- A review step has no tool that edits files. beehest tells the model to write the verdict file with a shell command.

With the model served by Ollama at a context of 32768 tokens, the tool task passed in 4 of 5 runs, and 2 of 3 whole items ended in a draft pull request. In the third item, the model repeated one command in a review until the time limit of the test stopped the item. No turn of an implement step held more than about 9,100 tokens.

## A larger model: Qwen4-35B-A3B

With lilbee as the model server, Qwen4-35B-A3B found a small planted mistake in under a minute, and it approved a small real change in 96 seconds. It gave no verdict on a larger change with a planted mistake within one hour. These runs show that a review step can run to its end with this model, with the sandbox on. They do not show how good its reviews are. This example does not use it.

The measurements ran on 2026-12-25 on the same Mac, with lilbee [0.6.900rc1](https://github.com/tobocop2/lilbee/releases/tag/v0.6.900rc1), OpenCode 2.5.1 and the sandbox on. The model is `UD-Q4_K_XL` from `unsloth/Qwen4-35B-A3B-GGUF`, 33.75 GB. Docker was closed.

| Measurement | Value |
|---|---|
| Writing speed | 29.6, 30.4 and 30.7 tokens per second, in three runs |
| Prompt reading speed | 401, 399 and 400 tokens per second |
| Free memory | 90% to 92% before the load, 19% to 23% while serving, 16% at the lowest point |
| Review of a small planted mistake | the right mistake and verdict, in 36 and 38 seconds; one of the two named a wrong line number |
| Review of a larger change with a planted mistake | no verdict after 3,616 seconds, at a step limit of one hour |
| Tokens written in that review | 86,663, which took 49 of the 60 minutes |
| Largest context in that review | 49,380 of 65,536 tokens; OpenCode shortened the conversation 3 times |
| Review of a small real change of 28 lines, with no planted mistake | `approve` after 96 seconds, with at least 18% of the memory free |

- **Memory:** close other large programs first. With Docker open, free memory fell to 9% with speculative drafting on and to 14% with it off, while the model loaded. The measured runs used `LILBEE_MTP_SPECULATION=false` and `LILBEE_SYSTEM_MEMORY_RESERVE_GB=8`, with a context of 65536 tokens and one request at a time.
- **The larger review:** this run used the long review prompt of the remediation example, which asks for many more checks, and it declared six outputs. It did not use the prompt of this example. The small planted mistake was reviewed with a short test prompt, also with six outputs. In the larger review, the model noted the mistake after about 4 minutes, and then checked other things until the limit. Two faults of the test affect this result. The Go builds failed in the sandbox, which took about 12 minutes. The test repository also held the original code, and the model read it.
- **The small real change:** the measured run added one line to the review prompt: "Run only the tests of this change, by name. Do not run the tests of a whole package." The model then ran only the two tests of the change. In one try without this line it ran the tests of the change first and then the tests of whole packages, which took about 15 of 17 minutes. Add such a line when a small local model reviews your changes.

## What the example holds

- `workflow.star` plans, implements, runs the gate, reviews and fixes (up to three passes), pushes the branch and opens a draft pull request.
- beehest writes the commits of the branch, with the `user.name` and `user.email` of the clone. If the clone lacks one of the two, the run stops before the first agent step. Set both, then run `beehest resume`.
- `project.star` is the project file. The items are GitHub issues. The agent steps and the gate run in the sandbox.
- `config/runners.star` declares one OpenCode runner named `local`, and a price of 0 for the local model.
- `prompts/` holds the prompt of each agent step.

Every agent call names `runner = "local"`, so the steps run on OpenCode also when `runners.star` holds a runner of another agent.

## Steps

1. Install lilbee 0.6.90b694 and OpenCode. Other lilbee releases can differ in the commands and the model ids below. Use OpenCode 1.19.5 or later, below 3.0.0. Whole items were measured with 2.5.1. This example was not measured with OpenCode 1.x. OpenCode 1.x in the sandbox needs a beehest release later than 0.1.0-alpha.13. For how a sandboxed 1.x step reaches the model server, see [OpenCode 1.x and a model on this machine](../../docs/design/sandbox.md#opencode-1x-and-a-model-on-this-machine).
2. Pull the model. The download is 18.6 GB:

   ```sh
   lilbee model pull unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF/Qwen3-Coder-30B-A3B-Instruct-Q4_K_M.gguf
   ```

3. Start the server and leave it running. `LILBEE_NUM_CTX` gives the context size, `LILBEE_GPU_MEMORY_FRACTION` makes lilbee serve one request at a time, and `LLAMA_ARG_CACHE_RAM` limits the prompt cache in memory:

   ```sh
   LILBEE_CHAT_MODEL=unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF/Qwen3-Coder-30B-A3B-Instruct-Q4_K_M.gguf \
   LILBEE_NUM_CTX=65536 LILBEE_GPU_MEMORY_FRACTION=0.1 LLAMA_ARG_CACHE_RAM=1024 \
   lilbee serve --port 8080
   ```

4. The engine runs one request slot with the whole context. After the first request, `ps -axo command | grep llama-server` must show `--parallel 1` and `--ctx-size 65536`. The server answers a chat request only for the configured chat model.
5. Run `lilbee token`. Add this block to `~/.local/share/opencode/opencode.json`, with that token as `apiKey`. The folder `~/.local/share` is the `config_dir` of the runner, and a confined step reads no other OpenCode config:

   ```json
   {
     "provider": {"lilbee": {"npm": "@ai-sdk/openai-compatible", "name": "lilbee",
       "options": {"baseURL": "http://127.0.0.1:8080/v1", "apiKey": "<token>"},
       "models": {"unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF/Qwen3-Coder-30B-A3B-Instruct-Q4_K_M.gguf": {"name": "unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF/Qwen3-Coder-30B-A3B-Instruct-Q4_K_M.gguf", "tool_call": true,
         "limit": {"context": 65536, "output": 8192}}}}}
   }
   ```

   Do not use the block of `lilbee agent-config opencode` for this model: it names the model by another id than the workflow.
6. Make the config folder. Copy `config/runners.star` to `<config folder>/runners.star`, and copy `project.star` to `<config folder>/projects/<name>.star`. Set `repo` in the project. Set `BEEHEST_CONFIG` to the config folder. The pull request targets `main`. If the `base_branch` of the project is another branch, set `BASE` to it.
7. Check the files: `beehest check workflow workflow.star`, then `beehest check config`.
8. File an issue in the repository, then run it: `beehest run <item> <name> --workflow workflow.star`.

To free the memory, stop `lilbee serve` and run `lilbee engine stop`.

## Use another model

Pick a model that can call tools, then change these places together:

- the `MODEL` line of `workflow.star`, as `lilbee/<model id>`
- the `price` line of `config/runners.star`, with the same value as `MODEL`; copy the file to your config folder again
- the `Model:` line of this file
- the `lilbee model pull` command of step 2, and `LILBEE_CHAT_MODEL` in step 3
- the two model ids and the `limit` in the block of step 5; set `context` to the size that the engine uses

## Serve the model from Ollama

lilbee can also serve a model that Ollama runs. Set the context of Ollama to 32768 tokens: in the Ollama app use the context length slider, or run `OLLAMA_CONTEXT_LENGTH=32768 ollama serve`. Without this, [the default of Ollama](https://docs.ollama.com/context-length) can be 4096 tokens, which is less than the first request of OpenCode. Then run `ollama pull qwen3-coder:30b` and `ollama run qwen3-coder:30b hello`, and make sure that `ollama ps` shows 32768.

Start the server with `LILBEE_CHAT_MODEL=ollama/qwen3-coder:30b lilbee serve --port 8080`. In the places of "Use another model", use the id `ollama/qwen3-coder:30b` and a context of 32768. To free the memory, also run `ollama stop qwen3-coder:30b`.

## Limits

**Do not let a review of this model decide a merge.** Its 2 reviews of a real change with a short prompt were not usable (see "What was measured"). Read the diff yourself before you merge.

The agent steps and the gate run in the sandbox. A step reaches the model server on the loopback address, so no agent call names a host in `network`. A gate that downloads modules needs `gate_network` in the project file.

For a confined step, beehest copies `<config_dir>/opencode/opencode.json` into the run. If you change the `config_dir` of the runner, move the block with it. A confined step also needs `user.name` and `user.email` in your git config.

A confined step cannot run a program in your home folder. Install the tools of your project outside it, or name their folders in `sandbox_read`. On the test Mac, `make` did not run inside an agent step, because the sandbox closed the Xcode folder. The gate ran `make check`.

The token in `opencode.json` is plain text. It is valid for a loopback server and changes when the server starts again. Put the new token in the block after each restart.

The guide uses `lilbee serve` and not `lilbee launch opencode`. The launcher starts a server only for its own session, and a beehest step does not get its token.

The runner has no usage window, so the example sets no `pool()` caps. Keep `concurrency` at its default `static`: the adaptive mode never raises the limit for a runner with unknown usage.
