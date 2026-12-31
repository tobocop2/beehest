# The Codex commands

The folder `plugins/codex/skills` lets a user drive beehest from a Codex chat. Codex 0.173.0 has no custom slash command, so each command is a skill. Each skill shows a beehest command, runs it, and reports the output. The files hold no method.

The files come from the same list as the Claude Code and OpenCode files: `internal/chatcommands`. After an edit to the list, run `make chat-commands`. The test `TestChatCommands_FilesMatchTheList` fails when a file differs from the list.

## Before you start

- Install `beehest` and put it on the `PATH`. Run `make build` and use `bin/beehest`, or install a release.
- Set up the config folder as in [getting started](getting-started.md#your-first-run).
- `beehest run` needs a workflow file: `workflow.star` in the current folder of the chat, or the file that `--workflow` names.
- Use Codex 0.173.0.

## Install

Copy each skill folder to `~/.codex/skills/` for one user, or to `.agents/skills/` in the project folder:

```bash
mkdir -p ~/.codex/skills
cp -R /path/to/beehest/plugins/codex/skills/* ~/.codex/skills/
```

## The five commands

| Action | Call | beehest command |
| --- | --- | --- |
| Queue an item | `$beehest-queue <project> <id> <title>` | `beehest item add <project> <id> --title '<title>' --body-file <file>` |
| Start or continue a run | `$beehest-run <item> [project] [--workflow <file>]` | `beehest run <item> [project]` |
| Show status | `$beehest-status` | `beehest status` |
| Answer a wait | `$beehest-answer <item> <text>` | `beehest answer <item> '<text>'` |
| Cancel a run | `$beehest-cancel <item>` | `beehest cancel <item>` |

A wait that sets `via` takes its answers as comments on the forge, so `$beehest-answer` refuses it.

Codex does not replace the arguments in the text of a skill. The skill tells the model that the arguments are the words after the call in the message. The file `agents/openai.yaml` of each skill sets `allow_implicit_invocation: false`, so the model does not start a command on its own.
