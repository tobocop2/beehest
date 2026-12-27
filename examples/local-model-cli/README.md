# Codex and Gemini on a local model

This example runs beehest with the Codex CLI or the Gemini CLI on a model of your own machine. No step uses a hosted model account.

[lilbee](https://github.com/tobocop2/lilbee) runs the model. [LiteLLM](https://github.com/BerriAI/litellm) stands in front of it, because each CLI speaks its own API and lilbee speaks chat completions. A runner gives each CLI the address of LiteLLM with `base_url`, and the variable that holds its key with `api_key_env`.

```
codex  ─┐
        ├─► LiteLLM 127.0.0.1:4000 ─► lilbee 127.0.0.1:8080 ─► model
gemini ─┘
```

## What was run

The runs used a Mac, LiteLLM 1.99.4, Codex 0.173.0, Gemini CLI 0.72.0, lilbee [0.6.900rc1](https://github.com/tobocop2/lilbee/releases/tag/v0.6.900rc1) and the model `unsloth/Qwen3.5-9B-GGUF/Qwen3.5-9B-Q4_K_M.gguf` (5.7 GB).

The small item of this guide finished once with each CLI: the implement step, the gate, a review with the verdict `approve`, and the push of the branch. In the Gemini run, the implement step needed a second try. In an earlier Codex run with no `output_tries` on the implement step, the model wrote no commit message and the item stopped.

## What the folder holds

- `workflow.star` implements one item, runs the gate, asks a second agent for a verdict on the diff and pushes the branch.
- `project-gemini.star` and `project-codex.star` are the project files. Each names its runner and model.
- `config/runners.star` declares the two runners.
- `litellm.yaml` is the complete config of LiteLLM.
- `gemini/` and `codex/` are the `config_dir` folders of the two runners.
- `prompts/` holds the prompt of each agent step.

## 1. Start the model server

Install [lilbee](https://github.com/tobocop2/lilbee), then pull the model and start the server:

```sh
lilbee model pull unsloth/Qwen3.5-9B-GGUF/Qwen3.5-9B-Q4_K_M.gguf
LILBEE_CHAT_MODEL=unsloth/Qwen3.5-9B-GGUF/Qwen3.5-9B-Q4_K_M.gguf LILBEE_NUM_CTX=32768 \
    lilbee serve --host 127.0.0.1 --port 8080
```

## 2. Start LiteLLM

Install LiteLLM in its own virtual environment:

```sh
python3.13 -m venv litellm-env
litellm-env/bin/pip install 'litellm[proxy]==1.99.4'
```

Choose a key of at least 8 characters for LiteLLM. In a second shell, in this folder, start it:

```sh
export LOCAL_MODEL_KEY=sk-choose-a-long-text
LILBEE_TOKEN="$(lilbee token)" LITELLM_LOCAL_MODEL_COST_MAP=True \
    litellm-env/bin/litellm --config litellm.yaml --host 127.0.0.1 --port 4000
```

The token of lilbee changes each time the server starts. Start LiteLLM again after you start lilbee again.

## 3. Set up beehest

Install [Codex](https://github.com/openai/codex) 0.173.0 or the [Gemini CLI](https://github.com/google-gemini/gemini-cli) 0.72.0. Then copy the files. `<config folder>` is the folder that `BEEHEST_CONFIG` names:

```sh
cp config/runners.star <config folder>/runners.star
mkdir -p ~/.config/beehest-local-model
cp -R gemini codex ~/.config/beehest-local-model/
cp project-gemini.star <config folder>/projects/<name>.star    # or project-codex.star
```

Set `source` in the project file to your repository. The gate writes its test report into `reports/`, so add the line `reports/` to the `.gitignore` of the repository and commit it. In the shell that runs beehest, set the key that you chose:

```sh
export LOCAL_MODEL_KEY=sk-choose-a-long-text
```

Write no key in `runners.star`, in the project file or in the workflow. `api_key_env` names the variable, and beehest reads its value when a step starts.

## 4. Run one item

The small item of this guide adds one file. The gate of the project files checks it.

```sh
echo "Add the file HELLO.md at the top of the repository. It holds the one line: hello" > task.md
beehest item add <name> add-hello --title "Add a greeting file" --body-file task.md
beehest run add-hello <name> --workflow workflow.star
```

The result is the branch `add-hello` in your repository.

## The runners

| Runner | CLI | `base_url` | Sandbox |
|---|---|---|---|
| `gemini-local` | Gemini | `http://127.0.0.1:4000` | `"on"`. The step reaches port 4000 and no other port of this machine. The workflow needs no `network` line. |
| `codex-local` | Codex | `http://127.0.0.1:4000/v1` | `"off"`, because beehest has no sandbox for Codex. Codex keeps its own sandbox. |

beehest gives Codex the address on its command line, so `config.toml` needs no provider.

`gemini/.gemini/settings.json` is required. It names the login method `gemini-api-key`, the only one with which Gemini calls `base_url`. A step with no sandbox does not start without it, and the config does not load without it when a project sets `sandbox = "off"`, as `project-codex.star` does. A step with a sandbox gets the method from beehest and no other line of the file, so the line that turns usage statistics off does not reach such a step. The sandbox closes every host that the project and the step do not name.

## Limits

- A small model often ends a turn with no result. Set `output_tries` on each step with `outputs`, as `workflow.star` does. A review of this model can be wrong. Read the diff yourself before you merge.
- Gemini reports 0 tokens for a step that goes through LiteLLM. Do not use a token count or a token cap of such a step.
- A step with `edits = False` has no shell on Gemini. So `workflow.star` gives the review step the diff as text.
- The runs were on macOS. This example was not run on Linux.
- These runs do not prove the hosted sign-in of either CLI.
- The shell of a step can read the key. Use a key that is only for this server.
- Codex warns "model metadata not found" for the local model.
- If the Gemini CLI, Node.js or git is installed below your home folder, name those folders in `sandbox_read` of the project.

To free the memory, stop LiteLLM and `lilbee serve`, and run `lilbee engine stop`.
