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

## A command in the background

`background-2x.jsonl` and `background-ends-2x.jsonl` are the output of `opencode run --format json --server <url>` of OpenCode 2.6.7 for Linux against a scripted model on the loopback address, byte for byte except the run folder, which is replaced by `/run`.

- `background-2x.jsonl`: a shell call with `background: true` (`sleep 170`), a shell call that writes the answer, then the last text. The `background_wait` line follows, and OpenCode keeps the run open. The recording ends there. A command that passes its own `timeout` gives the same `shellID`.
- `background-ends-2x.jsonl`: the command ends after 8 seconds. OpenCode wakes the agent, which then writes its answer, and the run exits with code 0.

`night-2x.tsv` holds the 270 tool calls of one real review on OpenCode 2.x that wrote its answer and did not end, in their order. Three commands went to the background and still ran at the end.
Each line has the end of the call in milliseconds, the tool, the state, and the id of the command that went to the background or `-`. The inputs and the outputs of the calls are left out.

## Refused model calls

`limits-2x.jsonl` holds the `error` line of six runs of `opencode run --format json`, byte for byte. Five are from OpenCode 2.6.7 and the line `provider.rate-limit` is from 2.2.5, both for Linux.
The provider is a local server that answers each call with a refusal. The key is made up. In order: a quota with `retry-after: 18000`, a quota with no time, a usage limit, a quota with status 402, a rate limit, and a wrong key.

`limits-1x.jsonl` holds the `error` line of six runs of OpenCode 1.19.5 for Linux against the same server, byte for byte except the value of the `server` header, which is replaced by `test`.
The plugin of beehest (`limits.js`) printed the first two, for a quota with `retry-after: 18000` and a rate limit with `retry-after: 3600`. OpenCode printed the others: a rate limit with no time, a quota with status 402, an overload with status 503, and a wrong key.

## The tools of a step

`tools.jsonl` holds one line for each `beehest run` of a workflow with one agent step, on OpenCode 1.19.5, 2.2.5, 2.5.1 and 2.6.6 for Linux, with `sandbox = "off"`.
The model is a scripted endpoint on the loopback address. It asks for the edit tool or the subagent tool when the request offers it, and it keeps the names of the tools of each request.

- `version`: the version of OpenCode.
- `edits` and `subagents`: the keywords of the step.
- `config`: the value of `OPENCODE_CONFIG_CONTENT` that beehest gave the CLI. The path of the run folder is replaced with `/run`. The rest is byte for byte.
- `tools`: the tools that OpenCode offered the model.
- `called` and `answer`: the tool that the model asked for, and what OpenCode answered. Both are `null` when the model found no tool to ask for. A session id is replaced, and the answer of 2.5.1 and 2.6.6 to a subagent call is cut after its first sentence.

The test compares `config` with the config of the present launch. Record again when it changes.

The constant `pinnedVersion` in `profile.go` names the version of the recording. Record again with a newer OpenCode before you raise it.
