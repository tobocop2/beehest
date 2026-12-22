# Recorded OpenCode output

The files come from `opencode run --format json` of OpenCode 1.19.5 (`opencode-linux-x64`, SHA-256 `588310a336fa3b9df36b3f0225b26f679d453efaad0cf3d66c3651ef3ec1647a`).
The event shapes (the types, the field names, the order of the lines) come from the 1.19.5 binary.
The values that a model writes (the text, the token counts, the cost) come from a stand-in model endpoint, because the free models of OpenCode were over their quota on the recording host.
The timestamps are the clock of that host. The session ids are random.

- `ok.jsonl`: one bash call, then the answer. Steps end with the reasons `tool-calls` and `stop`.
- `refused.jsonl`: the guard plugin refused the bash call. The call is a `tool_use` line with `state.status` `error` and `state.error` a plain string.
- `noguard.jsonl`: the same forbidden command with no plugin loaded. The call ran, with `state.status` `completed`, and the run exited with code 0.
- `error.jsonl`: an unknown model. The line has a top-level `error` with `name` and `data.message`, and the run exits with code 1.

## OpenCode 2.2.5

`ok-2x.jsonl` and `error-2x.jsonl` are the output of `opencode run --standalone --format json --model opencode/deepseek-v4.1-flash` of OpenCode 2.2.5 (Homebrew `opencode-v2`), with the prompt on stdin, byte for byte. They come from a real, paid model.

- `ok-2x.jsonl`: one shell call, then the answer. The tool is named `shell`, the call id is the `id` of the part, and the steps end with `tool-calls` and `stop`.
- `error-2x.jsonl`: the output of the same command line with no `--standalone`, on a machine where another process held the port of the background service. The error has `type` and `message`, and the run exits with code 1.

## The tools of a step

`tools.jsonl` holds one line for each `beehest run` of a workflow with one agent step, on OpenCode 1.19.5, 2.2.5, 2.5.1 and 2.6.6 for macOS, with `sandbox = "off"`.
The model is a scripted endpoint on the loopback address. It asks for the edit tool or the subagent tool when the request offers it, and it keeps the names of the tools of each request.

- `version`: the version of OpenCode.
- `edits` and `subagents`: the keywords of the step.
- `config`: the value of `OPENCODE_CONFIG_CONTENT` that beehest gave the CLI, byte for byte. It is empty when beehest set none.
- `tools`: the tools that OpenCode offered the model.
- `called` and `answer`: the tool that the model asked for, and what OpenCode answered. Both are `null` when the model found no tool to ask for. A session id is replaced, and the answer of 2.5.1 and 2.6.6 to a subagent call is cut after its first sentence.

The test compares `config` with the config of the present launch. Record again when it changes.

The constant `pinnedVersion` in `profile.go` names the version of the recording. Record again with a newer OpenCode before you raise it.
