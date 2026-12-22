# Recorded Claude Code output

## Subagents

The `subagents-*.jsonl` files come from `claude -p --output-format stream-json` with the model `claude-haiku-5-5`. The CLI ran alone, with the arguments that the adapter passes, and not under beehest. Each file keeps only the lines and fields that name the tools, the subagent, the answer and the token counts. The session id is a placeholder.

- `subagents-off.jsonl`: Claude Code 2.1.346, `--disallowedTools Agent Task Workflow`, a prompt that asks for a subagent. The tools are gone, and the answer is `NO TOOL`.
- `subagents-on.jsonl`: the same prompt with no denied tool. The run starts a subagent.
- `subagents-fork.jsonl`: the denied tools and a skill with `context: fork`. The skill still runs in a subagent.
- `subagents-code-review.jsonl`: the denied tools and the prompt `/code-review low`. The skill ships with the CLI, and it still runs in a subagent.
- `subagents-code-review-off.jsonl`: the same with `CLAUDE_CODE_DISABLE_BUNDLED_SKILLS=1`, on Claude Code 2.1.355. No subagent starts. Both runs review a change of one line in a small Go file, `total.go`.
- `subagents-edit.jsonl`: Claude Code 2.1.355 with no permission mode, as for a step with `edits = False`, and a project agent with `permissionMode: acceptEdits`. The subagent edits a file. In the same folder, the run itself could not edit a file. This file keeps only the permission mode, the tool calls and the permission decisions.
