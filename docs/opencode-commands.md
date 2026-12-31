# The OpenCode commands

The folder `plugins/opencode/commands` lets a user drive beehest from an OpenCode chat. Each command file shows a beehest command, runs it, and reports the output. The files hold no method.

The files come from the same list as the Claude Code files: `internal/chatcommands`. After an edit to the list, run `make chat-commands`. The test `TestChatCommands_FilesMatchTheList` fails when a file differs from the list.

## Before you start

- Install `beehest` and put it on the `PATH`. Run `make build` and use `bin/beehest`, or install a release.
- Set up the config folder as in [getting started](getting-started.md#your-first-run).
- `beehest run` needs a workflow file: `workflow.star` in the current folder of the chat, or the file that `--workflow` names. If beehest names one as missing, the command asks the user for it.
- Use OpenCode 1.19.5 or later, below 3.0.0.

## Install

To install the commands for one user, copy the files:

```bash
mkdir -p ~/.config/opencode/commands
cp /path/to/beehest/plugins/opencode/commands/*.md ~/.config/opencode/commands/
```

To install the commands for one project, copy the files to `.opencode/commands/` in the project folder.

To load the commands for one session, name the folder of the repository:

```bash
OPENCODE_CONFIG_DIR=/path/to/beehest/plugins/opencode opencode
```

## The five commands

| Action | Slash command | beehest command |
| --- | --- | --- |
| Queue an item | `/beehest-queue <project> <id> <title>` | `beehest item add <project> <id> --title '<title>' --body-file <file>` |
| Start or continue a run | `/beehest-run <item> [project] [--workflow <file>]` | `beehest run <item> [project]` |
| Show status | `/beehest-status` | `beehest status` |
| Answer a wait | `/beehest-answer <item> <text>` | `beehest answer <item> '<text>'` |
| Cancel a run | `/beehest-cancel <item>` | `beehest cancel <item>` |

A wait that sets `via` takes its answers as comments on the forge, so `/beehest-answer` refuses it.

The name of each command has the prefix `beehest-` because a colon in a file name is not portable. The text of each command is the text of the Claude Code command, with the slash commands renamed.

## Permissions

OpenCode has no field for a tool allow list in a command file. The bash permission of the user applies to each beehest command that the agent runs. To skip the prompt, add a rule such as `beehest status *` to the `permission.bash` setting of OpenCode.
