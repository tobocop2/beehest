# The sandbox of an agent step

Part of the [beehest architecture](../architecture.md).

The engine reads no text of a shell command. The sandbox is the control. The setting `sandbox` of an `agent` step runs the Claude Code sandbox on the shell of the step, and the operating system enforces it (Seatbelt on macOS, bubblewrap on Linux). With the sandbox on, a gate on this machine runs under a sandbox enforcer too.

The default is on. A project with no `sandbox` key runs its agent steps in the sandbox, and `beehest check config` prints one note for each such project. A project opts out with `sandbox = "off"` in its project file. A step with `sandbox = None` in a project with the sandbox on is refused (see [The trust boundary](trust.md#the-sandbox-is-on-by-default)).

A run stores its sandbox mode when it starts, so a change of the project file never changes a run in flight. A run recorded before the mode was stored runs with the mode off.

## The setting

`sandbox = sandbox(network = ["api.example.org"])` turns the sandbox on for the step.

| Key | Default | Meaning |
|---|---|---|
| `network` | empty list (no network) | The domains that the shell can reach. |

### The skills of a step

The sandbox loads no settings file, so the agent sees no skill of the runner. The prompt of a step declares each skill that the step needs with the template function `skill`, such as `{{ skill "review" }}` or `{{ skill .facts.vars.review_skill }}`. The function renders the plain name, and the engine gives the step each skill that the prompt declares, with a sandbox or without one. A name is a folder name: no path, no `..`; the render refuses any other name.

- With a sandbox, the step sees exactly the declared skills.
- Without a sandbox, the step sees exactly the declared skills too. The CLI has no flag that limits skills alone, and each setting source carries both its skills and its settings. So the launch empties the setting sources, and the engine passes what the step needs in its own `--settings` JSON: the attribution and the allow rules of the output files. The model, the permission mode and the allowed tools are launch flags, and the login is the config folder and token variables of the runner. The step does not read the `model`, `env`, `apiKeyHelper`, permission rules or hooks of the settings files of the runner or of the project.
- The remediation example declares skills in its prompts, so it needs an adapter that supports skills. Every adapter gives the declared skills to its CLI. Codex, Gemini and OpenCode have no line that loads a skill before the first turn, so a step with the `skill=` keyword does not start on such a runner.
- Codex loads each skill of `<CODEX_HOME>/skills` itself, and that is the folder where the engine finds the declared skills. The step also sees the other skills of that folder.
- Gemini loads the skills of `<GEMINI_CLI_HOME>/.gemini/skills`. With a sandbox, that folder is in the login folder of the run, and the adapter copies each declared skill into it, so the step sees no other skill of the owner. Without a sandbox, the step sees each skill of the runner.
- The plan mode of Gemini refuses the tool that loads a skill. For a step with `edits = False` that declares a skill, the adapter writes a rule into the policy file of the run that allows this one tool. It passes the file with `--admin-policy`, which keeps the policies of the owner. Gemini ignores that flag on a machine whose system policy folder holds a policy. On such a machine, the policy of the machine must allow `activate_skill` in the plan mode.
- OpenCode 2.x loads the skills that the prompt declares. The OpenCode adapter copies each declared skill into the folder `skills` of the run folder, and names that folder in the `skills` list of the inline config (`OPENCODE_CONFIG_CONTENT`), with a sandbox or without one. The plan opens the run folder, so the confined CLI reads the copy. Without a sandbox, the run also sees the other skills of the owner. OpenCode reports no skill calls, so its steps prove no skill (see agent-runs.md).

- The engine finds each skill at `<config folder of the runner>/skills/<name>`. A runner with no config folder gets the default folder of its CLI under the home folder, `~/.claude` for Claude Code. For Gemini, the folder is `<config folder>/.gemini/skills/<name>`. If that folder holds no `SKILL.md`, or the CLI has no default folder, the step does not start, and the message names the skill and the folder.
- `beehest check workflow --dry-run --project <name>` checks the skills before a round starts. The dry run collects the skills that the prompts of the walked item declare. Then it checks each runner of `runners.star`, of every agent, with the same code that a step runs at its start. It reads the config folder of that runner, or the default folder of its CLI when the runner has no `config_dir`, never only `~/.claude`. OpenCode has no default folder, so an OpenCode runner with no `config_dir` gets a line. For each runner and each missing skill, the check prints one line that starts with `runner <name>: ` and then the text of the step, and the command exits 1. The check reads the skills of the item that the dry run walks, so a skill on a branch that the walk does not reach is not checked. Without `--project`, the check reads no runner.
- The same dry run judges the sandbox of each agent call with four rules of the start of a step: the agent has a sandbox, its enforcer or bubblewrap can run, an agent that beehest confines has a config folder, and a model server that needs the sandbox has one. It does not judge the version of the CLI, because it starts no CLI. It asks for the runner of the call and for its fallback runner, and a refusal of either one fails the call. So a Codex fallback in a project with the sandbox on fails the check, and not the run that moves to it. A call that names no runner is refused only when every runner of the config is refused. The answer is for this machine: an enforcer or bubblewrap that cannot run here refuses the call. Without `--project`, the check judges no sandbox.
- If a skill folder holds a symbolic link, the step does not start, and the message names the skill and the link. A copy keeps a link as a link, and its target can be a file of the config folder. The skill folder itself can be a link: the copy reads through it.
- The Claude adapter copies each declared skill into a plugin folder in the run folder, `skills-plugin`, beside a manifest with the name `beehest-skills`. It passes the folder with `--plugin-dir`, which loads the skills. The setting sources stay empty in every launch, sandboxed or not, so no other user skill, plugin or hook loads, and a step that declares no skill gets none.
- The adapter also passes the plugin folder with `--add-dir`, as it does the folder of the data file. The flag loads no skill from the folder; it makes the folder a working directory, so `blockReadsOutsideWorkingDirectories` lets the Read tool and the shell read the files of a skill. The sandbox and the permission rules deny the write of the folder. The config folder of the runner stays denied.
- The CLI names a plugin skill `beehest-skills:<name>`. The adapter records it as `<name>`. A skill of any other plugin keeps its prefix, so it never counts as the named skill.
- A skill counts as called only when the CLI answers its Skill call with no error. A call that the CLI answers with `Unknown skill` does not count.

The work folder, the temporary folder and the shared git directory of a linked work tree are writable. No other path is. A step has no keyword that opens one.

- `sandbox = None` turns the sandbox off for the step. `beehest check workflow` prints a note for each such step, and in a project with the sandbox on it is a problem.
- A step that leaves out `sandbox` takes the default of the project.
- A step that needs `docker`, or another tool that the sandbox blocks, runs as a `command` step. A project whose agent steps all need such a tool sets `sandbox = "off"`.
- Each example under `examples/` states its `sandbox` in its project file. The example gives each agent step `sandbox(network = [...])` with the hosts that the step calls, or `sandbox()` for a step that calls none. A project that sets `sandbox = "off"` says why in a comment.

The project file also takes these keys. Each path is absolute or starts with `~/`.

| Key | Meaning |
|---|---|
| `sandbox_read` | Extra paths that a step can read. An agent step cannot write to them. A gate or a `command` step can write to one only when `gate_allow_write` covers it. For a Claude step, list folders (see [The paths of `sandbox_read`](#the-paths-of-sandbox_read)). |
| `sandbox_deny` | Extra credential paths. |

### The paths of `sandbox_read`

A Claude step reads each folder of the list, with the shell and with the Read tool. It cannot write to one, also through a link and also when the folder lies in the work folder.

- **A listed folder opens everything in it for reading.** This includes a `.env` file in it, because the `.env*` patterns cover only the work folder. List a folder that holds no private file. The credential paths stay closed.
- **The agent cannot read a single file of the list with its Read tool, or with a shell command that names the file.** Claude Code opens a path outside the work folder only as a folder. A script that the shell starts can still read the file. A gate and a `command` step can read the file. To let the agent read it, list its folder.
- A link in a listed folder opens nothing outside the list. When the listed path is a link to a folder, the step reads the folder through the link, through each other link of a chain and through its real path.
- If a folder above the listed path is a link in the home folder, the shell cannot read the folder by that path, and the Read tool can. List the real path.
- The files of a listed folder are data. The step does not load the settings, hooks, skills, commands, subagents, MCP servers or memory files (`CLAUDE.md`) of the folder. The agent can read these files as text.
- A path that does not exist opens nothing, and the step starts without it.

`beehest check config` and `beehest doctor` print a warning for a single file, for a folder below a link of the home folder and for a path that does not exist, when the project has the sandbox on and a runner of Claude. They apply the rules of [Refused paths](#refused-paths) as the step does.

### The record

The record of a step stores the sandbox that the step runs with, in the `/render` step beside the prompt. A replay reads the record and never the current default of the project. A record without the value replays as a step with no sandbox.

### The data file

A step with the `data` keyword gets one file in the state folder (see [Agent runs](agent-runs.md#the-setting-data)). The file is the only file of a folder of its own, `<state>/inputs/<item>.<step>/data.json`. The plan adds that one path to the read paths, after the check of the `sandbox_read` paths. It also passes that folder to the CLI with `--add-dir`, which makes it a working directory, and denies the write of the folder in the sandbox and in the permission rules. The phase derives the path from the state folder of the engine, the item and the step before each start of the agent, also for a queued or recovered phase. No record carries the path to the phase or the plan. A phase with data and no step name, from an older build, starts no agent. The recorded prompt names the path in its text, so a replay whose recorded prompt names another path stops with an error that says to start a new run. Such paths are the file of a run recorded at an older build, a `data.json` in another folder, and the file of this item and step under another state folder. It never adds the inputs folder or the state folder, which holds `dbos.db`. The sandbox denies the home folder, so the default state folder under `~/.local/state` stays closed except for this file. A data file inside a credential path stops the step. The permission rules keep `blockReadsOutsideWorkingDirectories`. A `Read` allow rule does not lift that block: the Claude Code settings reference says "No allow rule lets Claude's file tools through either block", and that a working directory does. So the folder of the data file is a working directory, and the agent reads the file with the Read tool or the shell. The file holds what the workflow passed and no credential.

### The output file

A step that declares `outputs`, or that has `edits = True` in a project with a repository, writes them to one file in the state folder. A step with `edits = True` may write `commit_subject` and `commit_body` there. The file is the only file of a folder of its own, `<state>/outputs/<item>.<step>/output.json`. The file belongs to the run, not to the sandbox plan: every launch opens it, with a sandbox, with a guard only, and with neither. For Claude Code, the launch passes its folder with `--add-dir`, which makes it a working directory, and one function writes the allow rules in every mode. In a sandbox the file is also in the read paths. The Write tool of Claude Code refuses to overwrite a file that the session has not read, and `blockReadsOutsideWorkingDirectories` refuses the Read of a file outside the working directories, so the output file must be in one. The folder holds no other file, so the CLI still blocks the read of the output of every other call, and the plan never adds the outputs folder. A phase that declares outputs and names an output file other than the one the engine derives for the item and the step, such as the file of a run recorded at an older build, starts no agent, makes no file at the old path, and says to run `beehest cancel` and then start a new run. A call that declares no outputs and does not edit, or has no repository, gets no folder. The launch names that one file for read and write, by its exact path. The enforcer of beehest grants the folder of the file. The adapter writes the path as one `Read` and one `Edit` allow rule with no `/**` tail. The Write tool obeys the rule, and Claude Code merges its path into the write paths of the sandbox, so the shell can write the file too. The adapter sets no `allowWrite` list. A step with `edits = False` runs in the default permission mode, which refuses every other write of the file tools, so the agent still edits no file of the work folder. OpenCode has no edit tool in such a step, so its shell writes the output file, and the prompt ends with the command for it (see [The OpenCode adapter and its limits](agent-runs.md#the-opencode-adapter-and-its-limits)). Codex and Gemini cannot write the file in such a step, so the runner writes it from the last line of the answer. The outputs folder and the state folder stay closed, so a step cannot write the output of another step or the state of the engine. An output file inside a credential path stops the step.

Claude Code does not escape the paths of its rules. So a data file or an output file whose path holds a glob character (`*`, `?`, `[` or `\`) stops the step, because its rule would open more than the one file.

If the agent ends with no output file, the error names each call on that file that the permission check of the CLI refused, by a rule or by the permission mode: a file tool that writes it, a file tool that reads it, and a shell call whose command names it as a whole word. The adapter reads these calls from the `permission_denials` list of the result line.

The engine keeps its own files for a commit in `<state>/commits/<item>.<step>`: the message, the list of the paths and the commit object. No sandbox plan opens that folder. A replay computes the path again, so a run that an earlier build started goes on.

The engine reads the output file only when it is a regular file of at most 4 MiB. A link, a folder, a named pipe or a larger file at that path is a problem of the output. While `output_tries` allows it, the next try corrects the file, and the error of the last try holds the text of the problem.

The file stays in the state folder. The temporary folders are shared by every run, so one step could write the output of another there. The work folder is tracked by git, so the file would dirty the tree of the item. The Write tool refuses a path in either folder without an allow rule.

The engine resolves the state folder to its real path once, when it opens the folder, so the output file, the data file, the prompt and the grant all hold one spelling. The sandbox compares real paths, so a grant that holds a link opens nothing.

On Linux, the sandbox ignores a write path that does not exist when the run starts. Before a try of a call that declares outputs, the engine removes the old output file and makes a new empty one, so the exact grant names a file that exists. A try that corrects a refused file keeps a regular file that has a content within the limit. An empty output file counts as no output file. Because the file exists, the Write tool asks for a Read of it first, and the folder of the output file, a working directory, lets that Read through.

### Forge data for a sandboxed step

In the sandbox, gh cannot read its config, and no forge credential may reach the agent. So no sandboxed step reads the forge itself. The engine reads the forge outside the sandbox, and the workflow passes the answer through the `data` keyword. In the remediation example, `queue` gives the queue audit the rows and the open pull requests of the pass, and `pr_history` gives the plan and the implementer the earlier pull requests of the item with their closing comments. The plan and the queue audit then need no network.

## What the Claude adapter sets

### Isolation flags

The adapter passes three flags, and `--add-dir` for the folder of a data file and for each `sandbox_read` folder:

| Flag | Effect |
|---|---|
| `--setting-sources ""` | Loads no user, project or local settings file, so a planted `excludedCommands`, allow rule or hook has no effect. |
| `--strict-mcp-config` | Loads no MCP server, because a local server runs with the access of the owner. |
| `--disallowedTools WebFetch WebSearch Agent Task Workflow` | Removes the two tools that ignore the domain list, and the tools that start a subagent. A step with `subagents = True` keeps the last three (see [Subagents of a step](agent-runs.md#subagents-of-a-step)). |
| `--add-dir <folder>` | Makes the folder a working directory, so the file tools and the shell read it. The sandbox and the permission rules deny the write. The CLI reference says the flag adds "additional working directories for Claude to read and edit files". |

It passes one `--settings` JSON that holds the sandbox object, and the permission rules.

Claude Code loads skills, commands, subagents and some settings from a folder of `--add-dir`. The empty `--setting-sources` stops that. It loads the memory files of such a folder only when `CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD` is on, so the adapter sets the variable to `0`.

### The sandbox object and the permission rules

- The sandbox object sets `enabled`, `failIfUnavailable` and `allowUnsandboxedCommands: false`.
- The base denies the home folder. `denyRead` holds `~/`. `allowRead` holds only the work folder, the shared git directory, the `sandbox_read` paths, the env file, the data file and the output file of the step. Outside the home folder, the sandbox reads every path that is not a credential path.
- The network list sets `allowedDomains` with `strictAllowlist`.
- The permission rules set `blockReadsOutsideWorkingDirectories`, deny the write of the data folder and of each `sandbox_read` folder, and deny `WebFetch` and `WebSearch`. For a step with outputs, they allow `Read` and `Edit` of the output file alone.

The adapter does not set `excludedCommands`, `allowLocalBinding`, `allowAllUnixSockets` or `allowAppleEvents`. It sets no `allowWrite` list, so it never puts the shared git directory in it. Claude Code makes it writable for a linked work tree and keeps `hooks` and `config` read-only, and an explicit entry could open them.

### The credential list

The engine owns the credential list:

`~/.ssh`, `~/.aws`, `~/.config/gh`, `~/.config/gcloud`, `~/.azure`, `~/.gnupg`, `~/.netrc`, `~/.npmrc`, `~/.pypirc`, `~/.git-credentials`, `~/.docker`, `~/.kube`, `~/.cargo/credentials*`, `~/.terraform.d`, `~/.config/op`, `~/.config/beehest`, `~/.claude*`, `~/Library/Keychains`, `~/.local/share/keyrings`, and the login folder of the runner. The login folder is the `config_dir` of the runner. For Gemini it is the folder `.gemini` in the `config_dir`.

The login folder of a runner can be a link, or hold links. The place that a link leads to is then a credential path too, also at the end of a chain of links and when it is a folder. This holds for the login folder of each runner in `runners.star`, not only for the runner of the step. So a `sandbox_read` path that names that place, a folder above it or a path in it stops the step, and the error names the runner and the link. This holds for each link that lies directly in the login folder, or directly in the folder of a login file that beehest copies for a run, such as `opencode/auth.json`. A link with no target and a loop of links add nothing. A place that is or holds the home folder adds nothing, because the home folder has its own rule. When the place overlaps the work folder, the step does not start. A `sandbox_read` path that overlaps the login folder of any runner in `runners.star` stops the step too, also when no link is involved.

One place stays readable. An agent that runs under the enforcer of beehest reads the system folders, such as `/etc` and `/opt`, in each step. The enforcer does not close a login that a link leads to in such a folder. Keep a login out of the system folders.

beehest reads the links once, before the step starts. A link that is made after that adds nothing to the plan of the running step. The next step reads the links again.

A step cannot remove an entry. `sandbox_deny` adds to the list.

Every file whose name starts with `.env` is denied, at any depth of the work folder and whether or not it exists when the step starts. The deny covers the files of the tree. It does not cover the content of a file that a commit stores (see [The history of the work folder](#the-history-of-the-work-folder)). The patterns are `<work>/.env*` and `<work>/**/.env*`. The sandbox and the file-tool rules both take the patterns. The CLI matches them when a file is used, so the plan does not walk the tree.

An agent that runs under the enforcer of beehest, such as OpenCode, has no CLI that matches the patterns. The runner gives the patterns to the enforcer as the deny list of the plan. Seatbelt denies the read and the write of a matching file, also one that does not exist yet. Landlock cannot close a file inside a folder that it grants, so it does not start the step when a matching file exists, and the note names the files. A file that the step makes after the start holds nothing of the owner, and Landlock does not look for it. Bubblewrap refuses a plan that carries the list.

Four example files do not hold secrets: `.env.example`, `.env.sample`, `.env.template` and `.env.dist`. The runner puts these whole names, which `model.EnvOpenNames` lists, in the plan as the exception list (`deny_read_except`). Landlock does not count a regular file with one of these names, in any case of the letters A to Z and at any depth, when it decides to start the step. A name that only starts with one of them, such as `.env.example.local`, stays denied. A name with a letter that only Unicode folds to an ASCII letter, such as U+017F for `s`, stays denied. A link with one of these names stays denied and still refuses the start, because the link can point to a secret. A file with a second hard link stays denied for the same reason. This also refuses an example file that a package manager hard-links from its store, as pnpm does under `node_modules`. Landlock sees one name of an inode, so a link to a secret outside the work folder looks the same. The refusal fails closed. To start the step, set `packageImportMethod: copy` in `pnpm-workspace.yaml`, or delete the example files. After the change, install the packages again so that `node_modules` holds copies. `Plan.Check` refuses an exception that is the whole text before the `*` of a deny pattern, such as `.env`. Seatbelt and the settings of Claude Code do not read the exception list and still deny these files. So a step under Landlock can read an example file, and the same step under Seatbelt cannot. An enforcer may close more than the list lets through, and never less. If the file holds a real secret, a Landlock step can read it: a project keeps no secret in an example file.

The adapter writes each path in two places:

- a denied read and a denied write in the sandbox;
- a denied `Read` and `Edit` rule for the file tools. A rule path is written as `//absolute`.

A path in the sandbox alone leaves the Read tool open. A path in the rules alone leaves `cat` open.

### Refused paths

A project whose `gate_allow_write` overlaps a credential path does not start its gate. The same holds for a `gate_allow_write` path that is, is inside or holds one of these, because a write there runs later outside the sandbox:

- `.git`, `.claude`, `.husky`, `.githooks`;
- the folder that `core.hooksPath` names.

`beehest check workflow` refuses a literal path with one of these names at any depth. A `gate_allow_write` path that is a link to a place that does not exist yet is checked at the place it points to.

`.claude` is refused in `gate_allow_write` and is not denied as a whole, because Claude Code writes its own state there. Only its settings files and hooks are closed.

A `sandbox_read` path is refused, when the project loads and when the step starts, if it:

- is `/`, the home folder or a folder above it;
- equals, holds or lies inside a credential path or a `.env` file;
- is a link that leads through such a path, when the step starts;
- lies below a `gate_allow_write` path of any project, or leads through a path below one, when the step starts.

For a path below a `gate_allow_write` path, list the `gate_allow_write` folder itself in `sandbox_read`. For example, a project with `gate_allow_write = ["~/go/pkg"]` and `sandbox_read = ["~/go/pkg/mod"]` does not start a step. Write `sandbox_read = ["~/go/pkg"]`. The same path in both lists is allowed when it is a folder that exists. If it does not exist, make the folder first.

A `gate_allow_write` path that is not a folder on this machine is refused when a step of its project starts, if:

- it does not exist, and a `sandbox_read` path of any project is missing in the same folder. The names can differ, because a disk can read two spellings as one name. Make the `gate_allow_write` folder;
- it is a file, and a `sandbox_read` path of any project is that file or leads through it. Remove the path from one of the lists.

These rules hold for an agent step, a gate and a sandboxed `command` step.

An agent step also does not start when a `sandbox_read` folder:

- is or holds a place where a step writes: the work folder, the shared git directory, the folder of an output file, the folder of the work folders, of the clones or of the outputs in the state folder, or the folder of the temporary folders. The folder could not stay closed to writes. The rule holds also for a path that does not exist yet;
- goes through a link in the work folder to a place outside it, because a step can change that link;
- has a character in its path that Claude Code reads as a pattern, such as `*` or `[`.

`beehest check config` reports the refusals that do not depend on the item.

### Write denies for hooks and git

A write path of a plan is exact. The plan follows the links of the folder that holds the path, and the command does not start when the path itself is a link. A path that the owner names, such as a `gate_allow_write` path or the config folder of a runner, is resolved before it enters the plan.

A CLI that beehest confines, such as OpenCode, gets the exact paths of this section as the closed write paths of its plan (`deny_write`). They stay readable. Seatbelt denies each one, also a path that does not exist yet. A step cannot move or remove a write folder of its plan, or a folder between that write folder and a closed path. It can move every other folder. Landlock cannot take a path away from a folder that it opens, so the enforcer starts the command under bubblewrap, which mounts each closed path that exists read only and each folder above it as a mount of its own. A program that renames a file from one of these mounts to another gets the error "Invalid cross-device link". `mv` then copies the file, and `git mv` fails. For such a folder, bubblewrap needs the option `--bind-fd` (see below), and a step does not start without it. A closed path that exists on a Linux host with no bubblewrap stops the step, and the note says to install it. The patterns below apply to Claude Code only.

The sandbox denies writes to these folders. The path deny names these folders at the top of the work folder. The patterns below and, on Linux, the launch walk cover the same names at depth:

- `<work>/.husky`, `<work>/.githooks`;
- the `core.hooksPath` folder;
- `.git`, in a plain checkout where `.git` is a folder. A step in a plain checkout cannot commit. A linked work tree, where `.git` is a file, can.

A `.git` that does not exist when the step starts stays in the list, so a `git init` at the top fails.

Write-deny patterns name these places at the top of the work folder and at every depth, each with its contents. Where the backend applies the patterns, a folder that a step makes later is covered. On Linux it is covered from the next launch of a step (see below):

- `.git/hooks`
- `.husky`
- `.githooks`
- `.claude/hooks`
- `.claude/settings*.json`

The top level has its own pattern, because the documentation of Claude Code gives no rule for a `**` that matches no folder. The patterns stay readable.

On Linux, the sandbox applies a write deny only to an exact path, or to a pattern with a trailing `/**` at the top of the work folder. Before each launch the engine therefore walks the work folder once and adds each of these paths that exists below the top as an exact write deny, at any depth: `.husky`, `.githooks`, the `hooks` folder of a `.git` folder or a `.claude` folder, and each `.claude/settings*.json` file. The walk does not enter a `.git` folder. It does not enter a `node_modules` folder either, but it adds the `.git/hooks` folder of each package of that folder, and of each package of a scope folder (a name that starts with `@`) in it, because a git dependency keeps its hooks there and the CLI leaves them open. It enters each package that is a real folder for the `node_modules` folder of that package, and it reads the `.pnpm` store folder of pnpm as a list of folders, each with one `node_modules` folder, so a package nested in a package and a transitive package of the store are listed too. It enters no link below the top, whether the link is a package, a scope folder, an entry of the store or the dependency folder of a package, so a link that leads back to the work folder cannot make the walk repeat. Bubblewrap 0.9.0 denies the target of a link path, and the real folder is listed where it lies. Bubblewrap 0.12 and later refuse a mount on a link, and the link-path entries are not measured there. Its cost is one folder read for each other folder of the work folder, and one for each `node_modules` folder, scope folder and store folder in it, at each launch, so it follows the number of packages and not their files. A step does not start when one of these hook places is a link of any kind: a link that loops (a link to itself, or links that point at each other), a link with no target, or a link to a folder or a file. The places are the closed paths (including the folder that `core.hooksPath` names), the hook patterns at the top of the work folder and each path that the walk lists. A path below a link that loops counts as a link. The reason is that bubblewrap 0.9.0 binds the target of a link path, and the link itself is only a name in the writable work folder. The shell of the step can move the link away, make a real folder and write a hook into it, and git runs that hook later, outside the sandbox. A write through the link fails, but the move does not. A link that loops is the one case where the bind itself fails with "Too many levels of symbolic links", and then every shell call of the step fails while `claude` exits 0. A real folder or file at the place is bound itself and cannot be moved. The parent folder of a place that lies below the top (for example `ci` for `ci/hooks`, or a `.claude` folder that holds `hooks`) is not bound by the plan. With bubblewrap 0.9.0 alone, a step can move that parent away, make the folder again and write a hook. A real `claude` 2.1.334 run refused the move ("Device or resource busy"), so the leak is measured for bubblewrap and not for that CLI. The link check does not change this. The hook that such a move plants runs nowhere in a lane clone, because the config of the lane clone holds `core.hooksPath=/dev/null` (see [the git of the engine](#the-git-of-the-engine)). A nested repository that a step makes has its own config, and the lane setting does not reach it: the hooks in its `.git/hooks` run when the owner runs git inside it. This limit stays open by design. A tracked link at a hook place, for example a link to a shared hooks folder, therefore stops the step until the owner replaces it with a folder or sets `core.hooksPath` to the shared folder. A link at `.git`, `.git/hooks`, `.claude`, `.claude/hooks` or a `.claude` settings file also stops a Claude step, because the CLI binds those paths itself, whatever the plan holds. The note says that the step did not start, names the path and says to replace the link with a folder or remove it. The check runs at every launch, a resume included, for every agent with a sandbox plan. A step with the sandbox off is not checked. A path that a step makes after the launch is not in the list, so it stays open until the next launch of a step, which lists it. The README of sandbox-runtime says that a glob entry naming an existing path applies as that path. A real `claude` run on a Linux host with a nested path whose name holds a glob character has not shown it yet.

Not proven: the patterns at depth are expressed in the settings only. The documentation of Claude Code shows `**` in a `denyRead` path (`~/**/.env`), names a wildcard `denyWrite` path, and says that on Linux and WSL2 a write deny on a file that does not exist yet holds. That statement covers a deny that is in the list when the step starts. It does not cover a path that a step creates after the launch: that path is not in the list, so it stays open until the next launch (see the bullet on the write rules at depth). The documentation gives no depth rule, and no rule for a folder that does not exist yet. A real `claude` run, the Linux smoke, must prove them.

These gaps stay open:

- the rest of a nested `.git`, made before or during the step (its `config` can name a hook command);
- `.claude/skills`, `.claude/agents` and `.claude/commands`.

### Environment

The CLI keeps `CLAUDE_CODE_OAUTH_TOKEN` for its own calls. A sandboxed run sets `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1`. The documentation of Claude Code says this strips credentials, by name or by value, from the environment of the shell and of other subprocesses.

On Linux the scrub variable also opens writes. With it set, Claude Code 2.1.334 binds `/home`, `/root`, `/tmp`, `/var`, `/opt`, `/run` and `/mnt` writable in the bubblewrap of the shell, although the write list names none of them. No setting of the CLI closes these binds. Without the scrub, the shell can read the credential of the CLI. So the run keeps the scrub, and beehest starts the CLI under an outer bubblewrap (see [The outer layer on Linux](#the-outer-layer-on-linux)).

### The outer layer on Linux

On Linux beehest starts the whole CLI of a sandboxed Claude step under one bubblewrap of its own. The sandbox of the CLI still runs inside it and still closes the reads and the network. The outer layer closes the writes and the unix sockets of the host:

    bwrap --ro-bind / / --dev /dev --proc /proc --tmpfs /tmp --tmpfs /run --bind-fd <number> <path> ... claude <arguments>

- The root is read only. A write outside the bound paths fails with "Read-only file system".
- The bound paths are the write paths of the step plan: the work folder (not for a step with `edits = False`), the temporary folder of the step, the run folder, the shared git directory of a linked worktree, the folder of the output file and the config folder of the runner. A path that does not exist is skipped. Beehest opens each write path with no symbolic link followed and gives bubblewrap the open file (`--bind-fd`), so the step does not start when a write path is a link.
- `--proc /proc` is a new proc mount. The bubblewrap of the CLI writes its uid map there and fails on the proc of the host.
- `--tmpfs /tmp` gives the CLI a private `/tmp`. The CLI makes its sockets there. A read path of the plan under `/tmp`, such as the review checkout, is bound read only into it. A read path inside a write path gets no bind of its own, so it is writable. The write path `/` is the one exception: it never contains another path, so a read path keeps its read only bind. No plan of the engine writes `/`.
- `--tmpfs /run` gives the CLI a private, empty `/run`. The services of a host keep their sockets there: the user manager and the buses of systemd, and the container engines. Such a service starts processes for its client outside the sandbox, and a read only mount does not stop a connect to a socket. Beehest binds back, read only, the file that `/etc/resolv.conf` leads to and each folder of the `PATH` that lies in `/run`. When a path leads through links in `/run` or `/tmp`, beehest makes these links again (`--symlink`) and binds the path at the end, so a program that `fnm` puts on the `PATH` still starts.
- A socket at another path, such as the one of Docker Desktop in the home folder, is hidden under the null device when it is at least one minute old at the start of the CLI. Beehest reads the list of the sockets from `/proc/net/unix`. A younger socket, and one that a service makes after the start, stay open. This includes the socket of a service that restarts during the step, and the CLI process can send a signal that causes a restart. The reason for the limit: bubblewrap fails when a socket that it must hide goes away, and a young socket is often one of a short command. If an older one goes away at the moment of the start, the step fails, and a new try helps.
- Three kinds of socket at another path stay open at any age, because the list of the kernel does not hold their real path: a socket of a service in another network space (a rootless container engine with its runtime folder outside `/run`), a socket that its service made with a relative path, and a socket that was renamed.
- A socket in a path of the plan stays open in the outer layer: a write path of the step, a `sandbox_read` path, a folder of the `PATH` that lies in `/run`, the folder of the CLI, and the system folders `/usr`, `/etc` and `/opt`. A step whose shell needs such a service, for example `docker` or `systemctl --user`, runs as a `command` step.
- The sandbox of the CLI closes each socket that stays open here for the shell, but only when the socket filter (seccomp) of the CLI is installed. The CLI also starts without the filter. The command `/sandbox` in the CLI shows if a part of its sandbox is missing. Beehest does not check this.
- An abstract socket has no path and belongs to the network, which the outer layer leaves open. The shell of the CLI has a network space of its own.
- The outer layer starts no network proxy and leaves the network as it is. The sandbox of the CLI keeps its own allow list.
- A plan with `close_network` set gets `--unshare-net`, a new network space with no address. The version call of the CLI and the resume check set it, because they need no network. They run under the same outer layer as the step. The usage read does not set it: it runs under the outer layer with the login folder of the runner and its own temporary folder as its only write paths, and keeps its network, because the CLI asks its own servers for the usage. On Linux the usage read refuses to start the CLI when bubblewrap cannot run, also for a project with `sandbox = "off"`. The reading is then unknown, and its reason says to install bubblewrap.

The outer layer starts in the same place as the enforcer of a CLI with no sandbox of its own, with the same plan. It is not a value of `sandbox_enforcer`: it leaves reads and the network open, so it cannot run a gate or an OpenCode step.

Before each sandboxed step, beehest runs `bwrap` once with `true`. Beehest needs a bubblewrap with the option `--bind-fd`: version 0.10 or later, or an older package to which the distribution added the option. If bubblewrap is missing or has no such option, or the host does not allow unprivileged user namespaces, the step does not start, and the note quotes the error of bubblewrap. The step never runs without the outer layer. To run the step, install bubblewrap and allow user namespaces, or set `sandbox = "off"` in the project.

A step on macOS has no outer layer. The Seatbelt sandbox of the CLI on macOS does not open these folders, and beehest adds none for a step.

### The usage read on macOS

The usage read of Claude starts the CLI under Seatbelt on macOS. On a system with no layer (Windows and others) the read refuses: the reading is unknown, the CLI never starts, and the reason says that usage is not read on that system. The refusal carries the same flag as a missing login, so the pool message for a runner with no usable reading does not say "Wait for it.": waiting does not give the system a layer.

The plan of the read on macOS:

- Write: the system devices, the login folder of the runner and one temporary folder (`CLAUDE_CODE_TMPDIR`) that the read makes and removes. The folder is the read's one added write path, as in `trust.md`. `/tmp` itself, the root that holds the folder and the folder of any other process stay closed. No Keychain folder is writable.
- Network: the allow-list proxy only, with the hosts `api.anthropic.com` and `platform.claude.com`. Seatbelt cannot filter by host name, so the proxy holds the list.
- `keychain` set: the profile adds the lookup of one Mach service, `com.apple.SecurityServer` (securityd), and no other. A leave-one-out measurement on a Mac found it the only service that a read of a Keychain needs. The service is not enough: the client reads the keychain file itself, so the profile also adds a read of one file, `~/Library/Keychains/login.keychain-db` of the user who runs beehest, and nothing else under `~/Library/Keychains`. The read is not a write: an add, a delete and a new keychain stay refused. Landlock and bubblewrap do not read the field.

Residual risk: Seatbelt cannot scope the Keychain grant to one item. securityd decides by the access list of each item. With the login keychain readable, the CLI can read any item that trusts `/usr/bin/security`, and the plan does not limit which. The owner decides whether that is acceptable. The login folder holds the login of the CLI, so a hostile hook there could read it anyway; the plan limits where it writes and where it sends. Not yet measured: a read by the real CLI on a logged-in Mac. That run settles the host list and whether the CLI uses `HTTPS_PROXY`.

### The edit rule of the work folder

From Claude Code 2.1.329, the scrub variable also forces the permission mode `default`. The CLI ignores `--permission-mode acceptEdits` and writes on stderr: "Permission mode forced to default", then "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB is set (allowed_non_write_users hardening). Declare allowedTools explicitly, or set CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=0 to opt out." In print mode, the default mode refuses each Edit and Write call.

The run keeps the scrub. For a step that may edit, the settings add one allow rule, `Edit(//<work folder>/**)`. An `Edit` rule covers every file tool that writes. A deny rule wins over an allow rule, so the closed paths and the credential paths stay refused. A step with `edits = False` gets no such rule. The data folder stays read only, and the output file keeps its own rule by its exact path.

A probe of CLI 2.1.330 with the full launch arguments measured this. With the rule, Write created a file at the top of the work folder and one in a subfolder. It refused `.git/hooks/pre-commit`, `.claude/settings.json` and a file outside the work folder. The bare tool names in `--allowedTools` let the write outside the work folder through, so the rule names the folder. The mode in the init line stays `default` and the stderr line stays, so the engine does not check the mode.

The rule is a pattern, so a glob character in the path of the work folder would change what it opens: a probe with the work folder `w[ab]` refused the folder itself and opened its sibling `wa`. A step that may edit, in a work folder whose path holds a glob character, does not start, as for the state files. A space in the path works.

The engine checks the result instead of the mode. A step that may edit fails when the CLI reports a refused Edit, Write or NotebookEdit call on a file of the work folder that no deny rule of the plan covers. That refusal means the rule of the work folder did not apply. The failure names each refused file and quotes the stderr of the CLI. The step gets no second try in the run, because the same launch refuses the same edit again. After a repair of the cause, `beehest resume` gives it one new try. A refused edit that a deny rule covers, such as a hook, an agent settings file or a `.env` file, is the rule at work: the step goes on, and its output decides it. The engine decides what a deny rule covers by the one test that the other sandbox checks use: a rule covers its own path, each path that its pattern matches and each path below either, without case and again with every link resolved. So `.ENV` and `.envs/dev.yaml` count as covered by the `.env*` rule.

Not proven: a real `claude` run that prints `env` in the shell must show that the token is gone. Until then, the shell may read the token and, with a non-empty `network` list, send it out.

The child environment holds no proxy variable. No step gets `SSH_AUTH_SOCK` (see [Agent runs](agent-runs.md)), and the plan denies the socket path that the engine holds in `SSH_AUTH_SOCK`, because a socket is a file. It sets `GIT_CONFIG_GLOBAL=/dev/null` and `GIT_CONFIG_NOSYSTEM=1`, because the base denies `~/.gitconfig`. A step that needs a proxy of the owner sets `sandbox = None`.

The CLI process keeps the `HOME` of the owner, so that its login works. The shell gets its own `HOME`: a new, empty folder `beehest-home-<run folder name>` in the temporary folder of the sandbox, made by the env file before the first command. Each step has its own folder, so no file of one step reaches the next. The Go command keeps its telemetry token and its build cache under the home folder, and the base denies the home folder of the owner, so `go test` fails there. The Go command has no environment variable that turns telemetry off: it reads the telemetry mode from a file in the config folder under the home folder. The env file writes the mode `off` at `.config/go/telemetry/mode` and at `Library/Application Support/go/telemetry/mode` in the new home, and sets `XDG_CONFIG_HOME` to `.config` there, so no `go` call of the shell starts a telemetry child that outlives the step. The build cache of the Go command starts empty in each step. A step whose worktree holds a `go.mod` reads the module cache that the engine filled (see [The Go module cache](#the-go-module-cache)); another step starts with an empty module cache. The env file sets `HOME` with the git variables.

The engine makes a temporary folder for each sandboxed step, `/tmp/b<uid>/<pid>-<n>` (mode 0700), where `<uid>` is written in base 36, `<pid>` is the process id of the engine and `<n>` counts from 0, and names it in `CLAUDE_CODE_TMPDIR`. The CLI keeps its temporary files in `<that folder>/claude-<uid>/` and gives the shell that path as `TMPDIR`, so the home folder of the shell is `/tmp/b<uid>/<pid>-<n>/claude-<uid>/beehest-home-<run folder name>`. The CLI gives the shell a fallback `TMPDIR` of its own when `<that folder>/claude-<uid>` is longer than 44 bytes, so the folder is short: the longest path, with the largest uid and pid, is 42 bytes. A test pins the limit. When the step ends, whatever its exit, the engine removes the folder with the run folder. When a plain removal fails, it makes each folder in it writable and tries again, because the Go command leaves its module cache read-only. When the engine is killed, the removal does not run. The next sandboxed step removes each folder of the user whose process id names a process that is gone, and keeps the folder of a running engine. A folder that has the pid of the engine itself, but that the engine did not make, is the leftover of a killed engine with the same pid, and the engine removes it. The gate sandbox uses the same pass for its copies. A step with no sandbox gets no such folder and no `CLAUDE_CODE_TMPDIR`.

A `mktemp` with no path writes to the temporary folder of the user on macOS, not to `TMPDIR`, and the sandbox of the CLI refuses it. The settings do not open that folder. A sandboxed run adds a line to the system prompt (`--append-system-prompt`) that tells the agent to give `mktemp` a path under `TMPDIR`. A script that calls `mktemp` with no path still fails in the shell of such a run.

The scrub drops `GIT_CONFIG_GLOBAL` by name. The engine writes the git variables to a file `sandbox-env.sh` in the run folder and names it in `CLAUDE_ENV_FILE`; the CLI sources the file in its shell after the scrub. The run folder holds only that file. The run folder is in the temporary folder of the engine, which the sandbox reads by default; the `allowRead` entry for the file matters only when the run folder is under the home folder.

With no global config, the clone has no `user.name` or `user.email`. The engine reads both with its own git at the worktree and sets `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL`, `GIT_COMMITTER_NAME` and `GIT_COMMITTER_EMAIL` in the child environment and in the env file. If either value is empty, the step does not start, and the note names `git config --global user.email`. A value in the config file of the clone goes before the global one, also an empty one, so the note names that file too. The engine commits with the same two values when it commits a returned message (see [workflow-files.md](workflow-files.md)). The shell gets no credential: a push from the shell still fails.

### The Go module cache

The shell of a step has no network, so the go command cannot download a module. The engine runs `go mod download all` outside the sandbox, with its own network, after every check that can refuse the step and just before the CLI starts. A step with no sandbox, or a step that the engine or the runner refuses (an adapter with no sandbox, Windows, a CLI that is missing or too old), runs no download. The download fills the module cache of the project, `<state folder>/gomodcache/<project>/`. It writes `go.sum` lines back into the worktree only when the committed `go.sum` lacks a line that the build needs, because the go command of the step checks each line against the checksum database and reads `go.sum` read-only. A tidy `go.sum` stays byte-identical. The items of a project share one cache; two projects never share one.

The go command never runs in the files that the agent wrote. The engine copies `go.mod`, `go.sum`, `go.work` and `go.work.sum`, and the `go.mod` (and `go.sum`) of each `use` folder and local `replace` folder, into a folder in the empty `HOME` of the download. It reads them through a handle on the worktree that no path leaves, and it copies regular files only. The download runs in that copy.

To find out whether the build needs a line that the committed file lacks, the engine runs two more downloads, each in its own copy of the original files, after the download of all: one that names each module of the `go.mod` requirement list, and one with no argument and `-mod=mod`. If either one changes the `go.sum` of its copy or fails, the build needs a line. The first finds a missing zip line and the second finds a missing `go.mod` line. This applies to a single module with a `go` line of 1.17 or later, where the requirement list holds every module that the build uses. If the engine cannot make a copy, it does not ask and writes back as it always has. For a `go` line before 1.17 (or none) and for a workspace, the engine does not ask either. A tidy module with a local `replace` was also measured to gain the same lines as before. So a tidy module of these kinds still gains the lines that only `go mod download all` adds. This is a known limit.

When the build needs a line, the engine writes each checksum file that the download of all changed back into the worktree, with the extra lines that only `go mod download all` adds: it writes a new file beside the old one and renames it over the old one, so the write never follows a link. The new file is `<name>.beehest`. The engine makes it with an exclusive create, which never follows or reuses an entry at that name, and with the mode of the old file less its execute bits. When any entry, a link included, is at that name, the engine writes nothing back: the step starts with the checksum file as it was, and the note names the entry.

The time of the download does not count against the time limit of the step. The total timer of the step stops while the download runs and starts again with the whole limit after it. The download has its own limit of 10 minutes.

The download runs in a fixed environment, built from nothing: the `PATH` of the engine, a new empty `HOME` that the engine removes after the download, `GOENV=off`, `GOFLAGS=-mod=readonly`, `GOPROXY=https://proxy.golang.org` with no `direct` fallback, the default `GOSUMDB`, `GOTOOLCHAIN=local`, the cache as `GOMODCACHE`, and `GOWORK` set to the `go.work` of the copy or `off`. No Go variable of the owner, no `.netrc` and no git config reaches it, so the go command never runs git and never downloads a toolchain. The engine writes the telemetry mode `off` into the empty `HOME`, at `.config/go/telemetry/mode` (which `XDG_CONFIG_HOME` names) and at `Library/Application Support/go/telemetry/mode` (macOS). With telemetry `local` or `on`, the go command starts a telemetry child that it does not wait for, and the child would keep running and writing into the home folder after the download ends. A write-back that fails after the engine makes its new file removes that file, so a later download does not find it in the way.

The engine does not download in these cases:

- The worktree has no `go.mod` and no `go.work`. The step gets no cache.
- The worktree has `vendor/modules.txt`. The go command reads the vendor folder, and the step gets no cache.
- A `use` path of the `go.work`, or a local `replace` path of the `go.work` or a `go.mod`, is absolute or outside the worktree. The engine reads these paths from the copies with `go mod edit -json` and `go work edit -json`. The step starts with the cache as it is, and the step result has a note that names the file and the path.
- A module file, or a folder on its path, is a link, or a module file is not a regular file. The step starts with the cache as it is, and the note names the link.
- The download fails, for example on a checksum mismatch, no network, or a `go` line newer than the go command of the engine. The step starts with the cache as it is, and the note holds the first line of the go error.

In the step, the settings put the cache in `allowRead` and in `denyWrite`, with an `Edit` deny rule for the file tools, and give no allow rule for it. The adapter also passes the cache with `--add-dir`, which makes it a working directory. `blockReadsOutsideWorkingDirectories` then lets the file tools read the source of a module, and lets a shell command name a path in the cache. The deny rules win over the working directory, so no tool writes there, and a credential path in the cache or behind a link in it stays closed. The env file exports `GOMODCACHE` (the cache), `GOPROXY=off`, `GOTOOLCHAIN=local` and an empty `GOFLAGS`. So the shell builds and tests with the modules in the cache, and a lookup of a missing module fails at once with `module lookup disabled by GOPROXY=off`. A step with no cache gets none of these lines. A step that adds a dependency cannot build it in that step; the next step start downloads it. The build cache stays under the home folder of the shell.

Gemini and OpenCode steps get the same cache and the same Go variables, in the environment of the CLI. The enforcer opens the cache for reads only. On Linux it has no right for `chmod` and `touch`, so a step can still change the mode and the times of a file there, and never its content. Gemini names it with `--include-directories`, and OpenCode with an `external_directory` rule, because the file tools of Gemini and of OpenCode 1.x refuse a path outside the work folder. The home folder of the owner is closed to these steps, so `GOCACHE` names a folder in the temporary folder of the step. Codex has no form for the sandbox plan, so no sandboxed step of Codex starts, and a step with no sandbox gets no cache.

The network allow list of the step does not change. The engine itself now reaches `proxy.golang.org` and `sum.golang.org`, for the module paths and versions in the files of the worktree. The proxy fetches a module that it does not hold from the host that the module path names, so data in a module path reaches that host; see [trust](trust.md#limits).

### The git of the engine

An agent can write the `.git` file of its worktree, the `commondir` file of its record and the git config of the clone. Every git call of the engine in a clone or a worktree therefore sets `GIT_DIR`, `GIT_COMMON_DIR` and `GIT_WORK_TREE` from the engine layout: `<state>/repos/<project>/.git` for a clone or a lane clone (`<state>/repos/<project>.lane.<item>/.git`), and the record under `.git/worktrees` whose `gitdir` file names the worktree for a worktree. In a project with a source or a forge, and in a project that the config does not hold, a folder that no clone holds a record of runs no git. A project that the config holds with neither has no clone: the engine runs git in its folder as the owner's git does, with the hooks off and local transports only, and the gate copy of such a folder takes its git folders from git in the copy before the gate command starts. A sandboxed step cannot write the `.git` folder of that folder, because `.git` is a closed name (see [Write denies for hooks and git](#write-denies-for-hooks-and-git)). A rewritten `.git` or `commondir` file does not move a call to another repository. The plans of a step and of a gate take the shared git folder of a worktree from the same records, so a rewritten `.git` file does not add a folder to the read list of the next step. A record that `worktree.useRelativePaths` writes names the worktree with a relative path, and the engine reads it from the record folder.

Each local call in a clone, a worktree or a project folder runs under the enforcer of the machine: Seatbelt on macOS, Landlock on Linux, and bubblewrap on a Linux host where Landlock cannot run. The call can write the clone, the work folder and the folder of a new worktree, and it has no network. It reads the system folders, the files of the git program and the paths that the engine names in the call. A program that git starts has the same limits. A call in a folder that only the engine writes runs with no enforcer: the push repository, the first clone of a project or a lane, and the temporary repository of a dry run or a tree id. The reads of the git config, which start no program, and the read of the branch in `beehest init` also run with no enforcer.

The engine itself does the part of a worktree command that changes the folder around the worktree. It makes the empty folder before `git worktree add`. It removes the empty folder after `git worktree remove`. It renames the folder of a move and writes the new place into the one record. The new place is in the file `gitdir.beehest` of the record before the rename, so the next add, move or prune ends a move that stopped half way. The engine also drops the records of worktrees whose folder is gone, and git itself drops none (`gc.worktreePruneExpire=never`).

The folder of a project with no clone can have its git folder in another place. The engine finds that git folder before the first step of a run and records it with the run. A git folder that appears later does not change what a call can write. [Packages](packages.md#projects-with-no-repository) lists the kinds of folder.

If no enforcer can run, a project with its sandbox on runs no git, and the error says so. A project with `sandbox = "off"` runs git with no enforcer there. In the folder of a project with no clone, `sandbox = "off"` always runs git with no enforcer.

Before a call, the engine lists the keys of the clone config with `git config --file <clone>/.git/config --list --null --no-includes`, which starts no program. It refuses the clone when a key is outside the allow list, and the call does not run. The allow list holds the keys that `git clone`, `git worktree add` and a local identity write: `core.repositoryformatversion`, `core.filemode`, `core.bare`, `core.logallrefupdates`, `core.ignorecase`, `core.precomposeunicode`, `core.symlinks`, `extensions.objectformat`, `extensions.refstorage`, `extensions.relativeworktrees`, `user.name`, `user.email`, `remote.<name>.url`, `remote.<name>.fetch`, `branch.<name>.remote` and `branch.<name>.merge`. It holds `core.hooksPath` only with the value `/dev/null`, which the engine writes into the config of each lane clone at every launch, so the git of the owner runs no hook from a lane clone. An include, a hooks folder, a filter, an fsmonitor and every key that a later git adds are refused. `core.hooksPath=/dev/null` stays on every call. The push of the build-host bank also runs with `core.hooksPath=/dev/null`, in each repository that it finds under the jobs folder.

A call of the engine in a clone or a worktree starts from `PATH`, `HOME` and `TMPDIR` of the engine process only, with `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, an empty `XDG_CONFIG_HOME`, `GIT_NO_REPLACE_OBJECTS=1` and `GIT_TERMINAL_PROMPT=0`. It reads no config file of the owner, so a `core.fsmonitor` command or a filter in a file that an agent wrote with the sandbox off runs on no call. The local gate job starts git the same way. The one read of the owner config is the value of `user.name`, `user.email` and `core.hooksPath` (`git config --get`), which starts no program. A call that reaches a remote as the owner of a project with no credentials also reads no config file. It takes the token of `gh auth token` for an https remote, and `SSH_AUTH_SOCK` for an ssh remote (see trust.md). It runs in the clone folder or in the push repository, never in an item worktree. The listing and the call are two processes, so a write to the clone config between them is not seen; the sandbox keeps the clone config read-only to the step, which closes that window for a sandboxed step only.

## When the step does not start

The step ends as `not-started`, with a note, when:

- the adapter of the runner has no sandbox, and it is not one that beehest confines, or the project has no enforcer that runs here (the note names the enforcer);
- the system is Windows (Claude Code runs commands there with no sandbox);
- the Claude Code version is below the minimum;
- the version cannot be read;
- git has no `user.name` or no `user.email` at the worktree.
- the git config of the clone holds a setting outside the allow list (see [The git of the engine](#the-git-of-the-engine)). The note names each setting and the file that holds it. A plan without the deny of the hooks folder never starts.

A Claude Code that does not know a sandbox key ignores it and exits with code 0, so the minimum version is the only guard.

No adapter falls back to a run with no sandbox. The adapter profile has a `Sandbox` capability and a `MinVersion`. An adapter without the capability refuses a sandboxed step, and the owner sets `sandbox = "off"` in the project on purpose. The OpenCode adapter has no sandbox of its own, so the runner starts the whole OpenCode process under the enforcer of the project (Landlock on Linux, Seatbelt on macOS), the one that runs the gate. The shell of OpenCode and every process it starts have the limits of the plan: the work folder and the temporary folder are writable, and the rest of the home folder is closed. The shared login folder of the runner is closed. A confined runner needs `config_dir`: with none, the step does not start and the note names `config_dir`. The run copies the login files that the profile names into a login folder of its own in the temporary folder and gives that folder to OpenCode as its data folder, so the session store of a sandboxed step lives for that step only, and a resume of an earlier session finds nothing. The shell can still read the login that the run uses. The run copies `opencode/auth.json` and `opencode/opencode.json` when the runner folder holds them, and skips each file it does not hold. A runner with a local model has no `auth.json`, and the step still starts. `XDG_CONFIG_HOME` names the login folder of the run and `OPENCODE_CONFIG_DIR` its `opencode` folder, so OpenCode reads the copy of `opencode.json` (for example the provider block of a local server) as its global config. No other file of `~/.config` reaches the run, and `OPENCODE_DISABLE_PROJECT_CONFIG=1` still keeps the config of the project closed. To use a provider, put its `opencode.json` at `<config_dir>/opencode/opencode.json` of the runner.

On Linux, the Claude Code sandbox needs `bwrap` and `socat`. beehest sets `failIfUnavailable`, so Claude Code exits at start when either is missing, and the step fails with no unsandboxed run. `make smoke-sandbox` ran the real CLI (Claude Code 2.1.333, bubblewrap 0.9.0) on Linux. The result is in "Proved on Linux" below. beehest installs no package.

### OpenCode and its own server

OpenCode 2.x runs each step through a server on the loopback address. The runner picks a free port P on 127.0.0.1 and starts `opencode serve --port P --hostname 127.0.0.1` under the enforcer of the step, with the plan of the step. It runs the step with `opencode run --server http://127.0.0.1:P` under the same plan. The server stops with the step. The runner makes a random password for each run and gives it to the server and to each client in `OPENCODE_PASSWORD`, so the server answers no other process on the loopback address.

The plan carries the loopback ports that the command connects to (`loopback` in the plan that the log names) and the one port that it listens on (`listen`). Only the server gets `listen`, with port P. The step gets P in `loopback`. Each port is in 1 to 65535, and a plan with another port does not start. The version read and the export question of a lost run get no loopback port.

Seatbelt allows connect on `localhost:N` for each port N of `loopback`, and bind, inbound connections and connect on the port of `listen`. No other port opens. Seatbelt has no rule that limits a port to 127.0.0.1 and ::1: `localhost` in a network rule means every address of the host itself. So a port of the plan also opens on the other addresses of this host, for example a listener on its LAN address. It opens on no other host.

Landlock (network ABI 4, Linux 6.7 or later) allows TCP connect on each port of `loopback`, and TCP bind and connect on the port of `listen`. Landlock limits TCP by port and not by address, so the enforcer runs a command whose plan has such a port in a new network namespace that holds only the loopback device (`bwrap --unshare-net`, so the host needs bubblewrap for a confined OpenCode 2.x step). A connect to any other address fails there on every port. A helper of beehest inside the namespace listens on 127.0.0.1 for each port of `loopback` and for the proxy port, and hands each connection to beehest, which connects it to the same port on 127.0.0.1 of the host. For the port of `listen` the direction is the reverse. Beehest binds that port on 127.0.0.1 of the host before the command starts, so no other process takes it, and the server does not start when the port is not free. When the server listens inside the namespace, beehest listens on the port of the host and hands each connection in. The two sides share one unnamed socket pair, which no other process can open. The bridge carries IPv4 loopback only. A Landlock plan with no loopback port runs with no namespace.

Before a confined step with a model starts, the runner starts a server on a second free port and asks it for the base URL of the model (`opencode api GET /api/model --server <url>`), under the plan of the step with no network. A host that is not a loopback address joins the domains of the plan, and the allow-list proxy carries it. The questions for the open work of the server (see [agent runs](agent-runs.md#the-opencode-adapter-and-its-limits)) run under the same closed plan. OpenCode calls a provider on a loopback address directly, not through the proxy, so the port of such a host joins the loopback list instead. When that port is not in 1 to 65535, the step does not start, and the note names the scheme, the host and the port and says to correct the provider in the config of the CLI. The proxy answers a plain request or a tunnel (`CONNECT`) for a host outside the list with status 403. The base URL of a model is its `settings.baseURL`. The first answer of a new server is empty, and the list fills in parts after it, so while the answer names no base URL for the model, the runner asks again every 50 ms. When no answer names it within one minute of the first ask, the step does not start, and the note says to add the host of the provider to `sandbox(network = [...])` of the step.

The server is ready when its own stdout carries its listen line and the line names port P; a connect to P is never the signal, so a listener of another process on P is never taken for the server. A line that names another port means that the server did not start, and the note names both. After the line the runner waits for a connect to P, which on the namespace path reaches the bridge once the server listens inside. The server of the models answer starts the same way. A server that exits before it listens ends the step with its exit code. If that code is 0, the step reads as not started. One exit is different. Another program can take P before the server binds it. Then the server says `Failed to start server. Is port P in use?`, or, on the namespace path, beehest cannot bind P. The runner starts the server again on a new port, on three ports in all, and the step attaches to the port of the server that listens. A run that exits with a code other than 0 and no cap carries the error line of the CLI as its note, after any note of the runner.

### OpenCode 1.x and a model on this machine

OpenCode 1.x runs a step with no server, so the runner reads the provider from the config. Before a confined step starts, it runs `opencode debug config` under the plan of the step with no network. It reads the base URL of the provider of the model: `options.baseURL` of the provider, else `provider.api` of the model, else `api` of the provider. A step that names no model gets the model of the agent that OpenCode runs, else the key `model` of the config. If the config names no model, no port opens and the step gets no note.

OpenCode 1.x has no command that names this agent, so beehest follows its order:

1. The default agent of the config (`default_agent`). If that agent is off, hidden, a subagent or missing, OpenCode fails the step.
2. `build`, then `plan`. An agent that is off, hidden or a subagent is left out.
3. The first other agent of the config. beehest does not read the order of these agents: it takes their model only when all of them have the same one.

If beehest cannot tell the model, no port opens, and the note names the fix: name the model in the step, or correct the agent in the OpenCode config.

If the host is a loopback address, its port joins the loopback list of the plan. No other port of the machine opens. On Linux, such a step needs bubblewrap, as an OpenCode 2.x step does. A provider on another host changes nothing: name its domain in `sandbox(network = [...])` of the step.

Write the host as `127.0.0.1` or `localhost`. For `localhost` in another form, such as `LOCALHOST`, for `0.0.0.0`, and for a short address, such as `127.1`, no port opens and the note says so. The same holds for a base URL whose host or port beehest cannot read, such as one with `${NAME}` as its host or port. The note holds no part of the base URL. For a hexadecimal address, such as `0x7f.1`, no port opens and the step gets no note. A provider on `[::1]` works on macOS only: on Linux its port opens, but the bridge of the sandbox carries IPv4 only.

If the call fails, or its answer cannot be read, the step starts with no loopback port, and its note says so. The note leaves out the error text of OpenCode, because OpenCode can print the whole config there, with the keys in it.

### A model server of your own

A Codex or Gemini runner can name the address of its model server with `base_url`, and the variable that holds its key with `api_key_env`. beehest gives Gemini the address in `GOOGLE_GEMINI_BASE_URL` and the key in `GEMINI_API_KEY`; with no `api_key_env`, the key is a fixed placeholder. beehest gives Codex the address as a model provider on its command line, and the key only in the variable that `api_key_env` names. The key is in no process argument and no workflow file, and the logs and the store redact it. The shell of the step can read it. The step can call every route of that server that the key allows.

A Gemini runner with `base_url` needs the sandbox: a step with no sandbox does not start. Gemini uses the address only with the login method `gemini-api-key`, and beehest sets that method for a step with a sandbox.

For a confined step, the rule for the network is this:

- If the host of `base_url` is this machine (`127.0.0.1`, `localhost`, or `[::1]`), the step reaches its port and no other port of the machine. The CLI calls it directly, not through the proxy. The step needs no `network` entry. Do not add the host to `network`: the proxy would then connect to every port of the machine.
- If the host is another machine, `base_url` opens nothing. Name the host in `sandbox(network = [...])` of the step.
- Forms of this machine that do not open a port, such as `0.0.0.0`, `LOCALHOST` and `127.1`, are refused when the config loads.

On Linux, a step with a loopback port needs bubblewrap, and `[::1]` does not work there, because the bridge of the sandbox carries IPv4 only. On macOS, the port also opens on the other addresses of this host, as [OpenCode and its own server](#opencode-and-its-own-server) says. Codex has no sandbox in beehest, so a Codex step runs with `sandbox = "off"`.

Claude runners refuse `base_url`. An OpenCode runner refuses it too: OpenCode reads the address from its own `opencode.json`.

## The gate under the sandbox

When a project turns the sandbox on and builds on this machine, the gate command runs under a sandbox enforcer.

### The plan

The enforcer lets the command:

- read the system folders, the work folder, the shared git directories of a linked work tree and the `sandbox_read` paths, and nothing else under the home folder;
- write the work folder, its own temporary folder (the command gets it as `TMPDIR`, and `TMPPREFIX` points into it, so a here-document of zsh works) and the `gate_allow_write` paths;
- connect to the `gate_network` domains through one local allow-list proxy.

If the gate starts a tool that is installed under the home folder, such as a mise shim or a program in `~/go/bin`, list the folder of that tool in `sandbox_read`. For example, a gate whose `golangci-lint` is in `$HOME/go/bin` needs `sandbox_read = ["~/go/bin"]`.

The kernel limits a TCP connection by port only. The enforcer lets the command connect to the port of the proxy, on any address, and to no other port. The command can connect to no unix socket outside its plan. The enforcer does not limit UDP.

On Linux, the plan of a gate names no port that the command can listen on, and no project key adds one. A test that listens on a free port of `127.0.0.1` fails with `bind: permission denied`. A gate also cannot start `bwrap`, which fails with `setting up uid map: Permission denied`. A project whose tests do one of these gets no green local gate with the sandbox on. Run that gate on a build host that has `credentials = "none"` in its host block (see [A gate on a build host](#a-gate-on-a-build-host)). The gate runs outside the sandbox there. This does not work for a private repository: the host job clones it with the config of the host, and a host with `credentials = "none"` holds no forge credential.

The first line of the output of the gate is the plan, with the names of the variables that the command gets. The report of the gate step records it, and a replay reads the recorded result.

### The test report

The command of the project gate writes its report files (`test_report`, or the `report` of a step) in the copy of the work folder. When the command exits 0, `beehest` copies each file that the `test_report` glob matches and that did not exist in the copy before the command to the same name in the real work folder, where the gate reads it. A file that the copy already held, for example a tracked file, is never carried, so the gate never rewrites a file of the repository. `beehest` carries only a plain file with one name. A link, a folder, or a file with a second name (a hard link) fails the gate, and the output names the file. The command gets no extra right to write. `beehest` reads only inside the copy and writes only inside the real folder, through `os.Root`. It replaces a file or a link that is at the name in the real folder, and it carries nothing below a link to a folder. A `test_report` that is absolute or leaves the work folder with `..` is refused, and the gate does not run. Only the project gate does this. A command call, and a program gate, run as before. A gate in a folder with no `.git` writes its report in that folder, so it needs the folder in `gate_allow_write`.

### The variables of the gate

A gate in the sandbox gets the variables that a `command` step gets: the path, home, locale, proxy and certificate variables of beehest. It also gets each variable that `gate_env` names. This holds for the project gate, the gate program and the program gate, for the folder of the item and for a gate with `at`. The gate gets no other variable of beehest. The two variables of [Git in the sandbox](#git-in-the-sandbox) are also set.

A tool that reads `JAVA_HOME`, `GOFLAGS`, `DOCKER_HOST` or `DATABASE_URL` needs the name in `gate_env`. The code that the gate runs can read each value that the project names, and so can the code of a fetched pull request. Name no variable that this code must not know. The config refuses a short list of names (see [`project(...)`](configuration.md#project)) and accepts every other name, also the name of a secret that the gate needs, such as `SONAR_TOKEN`.

The first line of the output of the gate names each variable that the command gets, and each `gate_env` variable that beehest does not have. When the command fails or reaches its time limit, beehest names them again after the output of the command, because the report of a gate keeps only the end of a long output. It does not do so when that output starts with `beehest sandbox: `, the start of the message for a command that did not start. No line holds a value.

### Git in the sandbox

The plan closes the home folder, and git stops on a config file that it may not read. So no run in this sandbox reads a git config file of the owner or of the machine: the project gate, the gate program, the program gate, the gate of joined items and a command step. A run with no sandbox reads them as before. Before this rule, a sandboxed run read the config file of the machine.

For each run, `beehest` writes the file `beehest-gitconfig` in the temporary folder of the run, and sets:

- `GIT_CONFIG_GLOBAL` to that file;
- `GIT_CONFIG_NOSYSTEM=1`.

The file holds `user.name` and `user.email`, as the git of the engine reads them for the work folder. It sets `core.excludesFile` and `core.attributesFile` to `/dev/null`, so git does not look for `~/.config/git/ignore` or `~/.config/git/attributes`, and prints no warning about them. It is the global config of the run. The config of a repository and `git -c` win over it, and `git config --global` writes to it until the run ends.

A run does not have these settings of the owner and of the machine:

- `user.name` and `user.email`: the file holds them. A test that commits works. When the git of the engine has no name or mail address, git refuses the commit.
- `init.defaultBranch`: `git init` uses the default of git.
- `url.<base>.insteadOf`: git fetches the address as written.
- `safe.directory`: the folders of the run belong to the user of `beehest`, so git does not ask for it there.
- A global ignore file: `git status` also shows the files that only this file ignores.
- `filter.lfs`: git LFS sets its filters in the config of the owner or of the machine, so a checkout in a run keeps the pointer files.
- `protocol.file.allow`: git uses its default, which refuses a submodule that is a local path.
- Every other setting, such as a credential helper, `core.autocrlf` or `core.hooksPath`.

A command that needs one of these sets it itself, for example with `git config --global init.defaultBranch main`. The two variables of `beehest` replace a `GIT_CONFIG_GLOBAL` or `GIT_CONFIG_NOSYSTEM` that `gate_env` or the call names, also when `sandbox_read` lists the file of the owner. A gate that must read that file sets the variable in its own command.

A test that makes its own home folder and writes `.gitconfig` there does not get that file, because `GIT_CONFIG_GLOBAL` wins over the home folder. Such a test sets `GIT_CONFIG_GLOBAL` itself.

### The gate lists

The project file keeps three lists for the gate, and `beehest` records them. The enforcer applies them to a gate that runs on this machine.

| Key | Default | Meaning |
|---|---|---|
| `gate_network` | empty list | The domains that the gate command can reach. |
| `gate_allow_write` | none | Extra paths that the gate command can write. A relative path starts at the work folder. No `sandbox_read` path can lie below one, and a path in both lists must be a folder that exists (see [Refused paths](#refused-paths)). |
| `gate_env` | empty list | The names of the extra variables of beehest that the gate command gets. |

### Choice of the enforcer

The project key `sandbox_enforcer` names the enforcer. It holds for the enforcer of the gate and of the copy of the head that the engine push makes (see [push](workflow-files.md#push)), not for the sandbox of Claude Code in an agent step, and not for [the outer layer on Linux](#the-outer-layer-on-linux).

| Value | Meaning |
|---|---|
| `auto` | The default. Picks the best enforcer that can run here: `landlock` on Linux, `seatbelt` on macOS. A key that is set and empty is refused. |
| `landlock` | The Linux Landlock enforcer. |
| `seatbelt` | The macOS enforcer. |

Platform support:

- Linux: `landlock` needs Linux 6.7 or later (Landlock ABI 4), because older kernels cannot limit TCP connections.
- WSL2 runs a real Linux kernel, so it can use `landlock` when the kernel is 6.7 or later. beehest does not detect WSL. A kernel below 6.7 makes the check fail.
- WSL1 has no Landlock, so its check fails and the gate is refused.
- Windows without WSL is refused.

### The seatbelt enforcer

The `seatbelt` enforcer runs the command under `sandbox-exec` with a Seatbelt profile that beehest generates from the plan. The profile:

- denies everything by default;
- allows reads and writes by the paths of the plan, and reads of the folders of macOS that every program loads from (`/System`, `/Library/Apple` and the shared cache of the libraries). It adds no other folder: a plan that needs `/usr`, `/etc` or `/opt` names them, as the plan of a gate does;
- allows TCP connect to the port of the proxy on localhost only;
- grants no unix socket;
- lets a command read the arguments, the environment, the program path and the open files of itself only. It reads those of no other process, beehest and the children of the command included. It can still list the processes of the machine, with the number and the short name of each. A program that asks macOS for the command line of its child gets an error, such as `info()` of a Java `ProcessHandle`, and `lsof` does not work;
- lets a command signal the processes of its own sandbox only, so the time limit of a gate step ends the process group of the step. A child that left the group can live on (see [the gaps of a job on this machine](hosts.md#a-host-job-on-this-machine)). A command cannot signal beehest, a command of another sandbox that runs at the same time, or any other process of the user;
- allows a Mach service lookup by name only, for the few services that the system libraries need (user and group names, logging, preferences, notifications). A command cannot reach launchd or any other service to start a job. A plan with `keychain` set adds the lookup of securityd (`com.apple.SecurityServer`) and nothing else.

The profile text holds no path. beehest passes each path to `sandbox-exec` as a `-D` parameter, so a path cannot add a rule. A command can stat any path, but it cannot read a file that the plan does not list.

Apple deprecated `sandbox-exec`, and every macOS still has it. The check of the enforcer fails, `auto` finds no enforcer, and the gate is refused, if:

- `/usr/bin/sandbox-exec` is missing;
- the system refuses the profile;
- a probe write outside the plan succeeds.

The gate never runs unconfined.

The Apple tools in `/usr/bin` (`git`, `make`, `clang` and the others of Xcode) are shims that ask `xcrun` for the real tool. `xcrun` reads the developer folder of Xcode or the Command Line Tools and keeps a cache file.

At start, the engine runs `xcode-select -p` once with its own environment, before any head code runs. A `DEVELOPER_DIR` in that environment wins. The engine checks the developer folder at start, with the rule of `sandbox_read`. If the check fails, the run does not start, and the message names `DEVELOPER_DIR` and `xcode-select`. `beehest doctor` makes the same check. The plan of a gate command, and the plan of an agent CLI that beehest confines (OpenCode and Gemini), then holds, read-only, the developer folder, the `.app` bundle that holds it (Xcode) and `/Library/Preferences/com.apple.dt.Xcode.plist`. The profile has no preference rule: the plan opens a file, and no preference domain. The command gets `DEVELOPER_DIR` set to that folder and `xcrun_db` set to a file in its own temporary folder, after every other variable, so a request environment cannot change them. The cache then lives and ends with the temporary folder, and the plan opens no new write.

One function builds this part of a plan for both. For an agent CLI it applies to each start: the step, a review with `edits = False`, the server of the CLI, the version call and the question that a resume asks. Claude Code makes its own sandbox on a Mac, so beehest gives it no plan there.

If `xcode-select` names no folder, the plan holds none, and the enforcer refuses a shim with a message before it starts. An agent step whose first git on the `PATH` is such a shim does not start, and the [git check](runtime-checks.md#git-in-the-sandbox) names the fix. A gate command or an agent step then uses the same tool from another folder, such as the one that Homebrew installs, with the libraries of that tool in `sandbox_read`. If the license of Xcode is not accepted, the gate fails with the license message, as it does outside the sandbox.

A change under `internal/sandbox/seatbelt` must pass `make check-darwin` on a Mac before it merges, because `make check` runs on Linux and does not compile the macOS code.

### The copy of the work tree

Landlock rights inherit down a folder, so a rule cannot close `.git` below a writable work folder. For this reason the gate command never works in the real work folder.

When the work folder is a git work tree, `beehest` makes a detached worktree of its head in the temporary folder of the gate. It grants that copy whole, and removes it when the gate ends. The command can make, move and remove any file or folder at the top of the copy, such as `coverage.out`, `bin` or `node_modules`.

The real work folder is not in the plan. The real git folder is read-only in it; the copy needs it to read the history, so the command can read its config and hooks. The command cannot write:

- the hooks of the repository;
- the folder that `core.hooksPath` names;
- the `.husky`, `.githooks` and `.claude` folders of the real work folder.

So it cannot plant a hook or an agent setting that runs later as the owner. A `gate_allow_write` path that is, holds or lies in one of them is refused.

The copy removes these things from the gate:

- The gate cannot write the git index or the git objects. `git add`, `git commit`, `git stash` and a tool that installs hooks (`pre-commit install`, a `go generate` that runs `git add`) fail with a permission error. Read-only git works: `git status`, `git diff`, `git ls-files`, `git rev-parse` and the version stamp of `go build`. See [Git in the sandbox](#git-in-the-sandbox).
- The copy holds the files of the head commit only. The gate tests the commit, not the working tree: a change that is not committed is not tested. Untracked and ignored files (`node_modules`, build output, `.env.local`, fixtures that are not tracked) are not in the copy, and submodules are not checked out.

The `.env` files of the head are in the copy.

### A work folder with no .git

A work folder with no `.git`, such as the folder of a project with no repository, has no copy, so the gate would write the real folder, where a planted `.husky` folder or `.claude` setting runs later as the owner, and Landlock cannot close a name below a writable folder. For this reason the plan gives such a folder to the gate for reading only. The gate of such a folder works in the work folder itself.

- The gate writes its temporary folder and the `gate_allow_write` paths.
- A `gate_allow_write` path that overlaps a closed name of that folder, or the folder itself, is refused, so the gate does not start.
- Exception: the folder that `beehest` makes for an item with no work folder. `beehest` made it for the gate alone, and the gate may write it.

This rule covers the project gate (the `gate` key of the project) and the program gate alike. If a gate in a folder with no `.git` writes a report or build output into that folder, the write fails with "Permission denied". List the folder for that output in `gate_allow_write`, for example `gate_allow_write = ["reports"]`.

Known limit: the enforcer has no right for `chmod`, so a gate can still change the mode of a file in the read-only folder, for example mark it executable. The content of the file stays unchanged. A gate with a copy is not affected, because it changes the copy.

### The program gate

A program gate (a `gate` call with `run`, such as the gate of `batch_merge` with `gate_run`) runs under the same enforcer, the same copy and the same plan as the project gate. `gate_network`, `gate_allow_write` and `gate_env` apply to it. `beehest check` prints no note for it, because it is not outside the sandbox.

The sandbox does not limit stdin or `max_new_processes` of a program gate.

### The sandbox of a command step

A `command` step with `sandbox = sandbox(network = [...])` runs under the same enforcer, the same copy and the same plan as the program gate. The step does not need `sandbox = "on"` in the project. The `network` list of the call replaces `gate_network`. `gate_env` does not apply: the call names its variables in `env`. The `sandbox_read` and `gate_allow_write` paths of the project apply, so a project grants the Go folders that its programs need there, and never the home folder. The gate gets them the same way, and the step has no other grant.
Git in the step works as in a gate (see [Git in the sandbox](#git-in-the-sandbox)). The step has no credential helper, no `gh` login and no SSH key. A write to the copy is lost when the step ends. See [`sandbox` of `command`](workflow-files.md#sandbox).

### The folder of the gate copies

Every copy lives in one folder that beehest owns in the temporary folder, `beehest-gate-<uid>`. The name of a copy holds the process id of beehest. Each copy is a unique folder (mode 0700) inside it.

The folder `beehest-gate-<uid>` must be a real folder, not a link, owned by the user, with no write right for the group or others. Otherwise the gate does not run, because another user could have made the name first on a shared temporary folder.

Removal:

- The copy is removed when the gate ends, also after a signal of `SIGINT`, `SIGTERM` or `SIGHUP`.
- The removal first gives the owner write rights on the folders that the gate left read-only.
- If the removal fails, the output of the gate names the copy.
- After `SIGKILL` or a crash the copy stays. The next gate removes every copy whose process is gone. It also removes, by path, the records of gate copies whose folder is gone from the repository of that gate.
- It never runs `git worktree prune`, so the record of a worktree that the owner made, whose folder is away (an unmounted disk), stays.

### Unix sockets on Linux

- On a kernel with Landlock ABI 9 or later, the kernel refuses a connection to a unix socket outside the plan, and the abstract socket scope refuses an abstract socket. ABI 9 is unverified on a real kernel: no machine of the project runs Linux 6.18 or later.
- On an older kernel, the seccomp filter of the next section also refuses `socket` for every address family with bit 0 set (`AF_UNIX`, `AF_KEY`, `AF_PACKET` and `AF_BLUETOOTH` among them). So the command makes no unix socket at all.
- `socketpair` stays open: its sockets have no name and reach nothing outside the command.

### Sockets that Landlock's TCP rules do not see

Landlock limits bind and connect only for a TCP socket. A kernel with Linux commit 854277e2cc8c (6.14 and later) checks for a plain TCP socket, so an MPTCP, SCTP stream or SMC socket passes the rules. An older kernel checks only for `SOCK_STREAM`, so an SCTP `SOCK_SEQPACKET` or a DCCP socket passes on every kernel. The command picks the protocol, so beehest cannot turn MPTCP off for it.

So at every Landlock ABI the helper first loads a seccomp filter that refuses, with EPERM:

- `socket(AF_INET or AF_INET6, SOCK_STREAM, protocol)` for a protocol other than 0 and `IPPROTO_TCP` (MPTCP, SCTP, SMC);
- `socket(AF_INET or AF_INET6)` of type `SOCK_SEQPACKET`, `SOCK_DCCP`, `SOCK_RDM` or `SOCK_PACKET`. The type is read without `SOCK_NONBLOCK` and `SOCK_CLOEXEC`;
- `socket(AF_SMC)` and `socket(AF_RDS)`;
- `io_uring_setup`, since an io_uring makes a socket without a `socket` call, and every system call of another interface than the native one (a 32-bit or x32 call), since the filter knows only the native numbers.

A datagram socket stays open with protocol 0 or an explicit one (UDP, ICMP), and so does a raw socket: Landlock limits neither. A program that asks for MPTCP and falls back to TCP, as Go's `net` package does, gets a plain TCP socket that the rules govern. On a processor architecture with no filter (beehest has one for amd64 and arm64), the enforcer is unavailable at every ABI.

`Check` runs a child that applies the same filter and the same Landlock configuration to a command that does nothing. A kernel or a container that refuses either makes the enforcer unavailable. The gate is then refused. At run time the helper gives these exit codes before the command runs: 127 for a program that is not found, and 125 for a plan that it cannot read, a plan with no command, a confinement that fails, and an exec that fails (for example EAGAIN or ENOMEM under a process or memory limit). After the exec the exit code is the one of the command, or 128 plus the signal number when a signal ended it.

### How the Linux helper gets its plan

The enforcer starts a copy of beehest with one argument, `--beehest-landlock-helper`. The plan, the words of the command and its environment go to the helper as one JSON text on a pipe, which the helper gets as descriptor 3. The command line of a process is readable by every user in `/proc/<pid>/cmdline` until the helper replaces itself with the command, so no part of the plan goes there: a login token or an `OTEL_EXPORTER_OTLP_HEADERS` value in the environment of a step stays off it. One argument holds at most 128 KiB, and a pipe has no such limit.

The enforcer writes the text while the helper reads it, because a pipe buffer holds 64 KiB. The helper reads the text, closes descriptor 3, and only then applies the plan, so the command holds no descriptor above 2. A text that does not arrive whole is a plan that the helper cannot read: it exits 125.

### When no enforcer can run

When no enforcer can run here, `beehest` runs no gate command outside a sandbox that the project asked for, and the gate does not run. The refusal text ends with the reason of the enforcer. The engine push is refused too, in every project, because its copy of the head always runs under an enforcer.

The same holds, even in a project that builds on a host, for:

- a `gate` call that names `run` and has no `host`;
- the gate of `merge`.

A program gate with no `host` runs on this machine. So does one with a `host` in a project that builds here.

A `command` with a `host` in a project that builds here also runs under the enforcer, with the same lists. A command whose sandbox cannot start fails with an error.

Each of these refuses in the step that starts the gate, with a note that says so. The refusal comes before the gate key, before any earlier pass is reused and before any gate program runs. The refusal is neither a pass nor a fail.

A run that recorded a gate pass while the sandbox was off keeps that pass when it resumes with the sandbox on. The replay reads the record and is not refused.

To run the gate on this machine, set `sandbox = "off"` in the project file. `beehest check config` prints the same note for each such project, and `beehest check workflow --project` lists each such call with its position.

When an enforcer runs on this machine, the gate of a project with no `sandbox` key runs in the sandbox. The gate reads nothing under the home folder except the `sandbox_read` paths, so a gate tool under it, such as a mise or asdf shim or `~/go/bin`, fails. `beehest check config` prints one note for each such project. To fix it, add the folders of those tools to `sandbox_read`, or set `sandbox = "off"`.

### A gate on a build host

A gate on a build host (a `build_host` other than `local`) runs outside the sandbox. The sandbox covers only a command that `beehest` starts on this machine. `beehest check config` prints a note for each such project that has the sandbox on.

### The key of a gate verdict

The reuse of a gate does not depend on the sandbox. A gate on this machine with the sandbox on refuses before it reads the key, so it never reuses a status that a run with the sandbox off posted. A gate on a build host still reuses a green `beehest/gate` status of the same head and the same key digest.

## What stays open

### Code left for the gate

A sandboxed agent step protects the owner from the shell of the agent. It does not protect the owner from code that the agent leaves for the gate. The agent can write a Makefile target, a package script or a git hook path, and a later `git commit` then runs that code outside the sandbox, as the owner.

With the sandbox on, the gate on this machine runs under the enforcer (see [The gate under the sandbox](#the-gate-under-the-sandbox)), which limits what that code can read, write and reach. A gate on a build host runs outside the sandbox, and it runs that code as the user of the host.

### Branches of a linked work tree

A linked work tree shares objects and refs with the repository that it is linked to, and a commit needs them. The shell of the agent can move any branch of that repository, for example with `git update-ref`. After the run, the engine compares the folder of a read-only step with its start and adds a violation line when HEAD or a tracked file changed.

Each item has its own lane clone. The lane clone is a `git clone --no-hardlinks --no-checkout` of the clone of the project, kept beside it as `<state>/repos/<project>.lane.<item>`, and the work tree of the item is a linked work tree of the lane clone. Beehest makes the clone in the folder `<state>/repos/<project>.new.<item>`, which no step can write, and renames it when it is complete. It holds its own copy of the git objects, so an open item needs that much disk, and when the project has a host block, `host.disk_floor_gb` refuses a new item when the free space is under the floor. Its `origin` is the address of the remote, and a fetch of the project copies the remote branches into each lane. A move of a branch in one lane changes no other lane and not the clone of the project. A work tree of the old layout, linked to the clone of the project, is refused, and the error names the folder to move away.

The lane stays after the release of the item, because it holds the commits of the item that no push has sent. A later run of the item uses the same lane. A lane costs about one git folder of the project (26 MB for this repository). To remove the lane of an item that is done, push or drop its commits, then delete the folder `<state>/repos/<project>.lane.<item>`.

The state folder and the temporary folder (`TMPDIR` when it is not empty, else `/tmp`, made absolute against the working folder) must lie outside the `source` folder of every project. If one lies inside, an agent session that the owner opens in the source folder is a parent of every lane clone, and it can load context files and skills that an agent step wrote there. `beehest check config` and every command that starts the engine refuse that layout. Both resolve links in the two paths first, as the OS does: a `..` after a link goes to the parent of the folder that the link leads to, and a link whose target does not exist yet leads to that target. On a file system that ignores case, a path that differs only in case counts as the same folder. A folder that only starts with the same name as the source folder is not inside it. The reverse layout is allowed: a source folder that lies inside the temporary folder, such as a clone under `/tmp`, is accepted. Every user of the temporary folder makes a fresh folder with a prefix of its own (the run folder, the review folder, the gate folder), so a source folder in the temporary folder is never the parent of one. A source folder that is the temporary folder itself is refused, because the temporary folder then lies inside it. The test `TestCheckTempOutsideSource_AcceptsASourceFolderInsideTheTempFolder` pins both cases. The refusal names the folder as written, not as resolved. It names that folder, the source folder, the project and the variable to change: `BEEHEST_STATE_DIR`, or `XDG_STATE_HOME` when that variable set the path. The refusal of the temporary folder names `TMPDIR`, also when the folder is the default `/tmp`. When both folders lie inside a source, the refusal of the state folder comes first. `beehest doctor` judges both folders. `beehest check workflow --project` judges the temporary folder only. The review checkouts, the disposable copy of a gate and the folders of a run all lie under the temporary folder, so no checkout lies inside a project.

A step with `edits = False` runs in a fresh checkout of the head of the item, made like the disposable copy of a gate and discarded when the step ends. With `at`, the checkout is at the head that `pr_fetch` returned. The folder of the checkout is `<temp>/beehest-review-<uid>/state-<id>/<project>/<item>/<step>`, where `<id>` is the id of the state folder. Two state folders at different paths then use different checkouts. An open run in a copy of a state folder keeps the id of the original, so do not resume it in both. A run that started before the id existed uses no `state-<id>` folder. A rerun of the step discards the old folder and makes the checkout at the same path, so a resumed session finds its working directory. The sandbox denies the write of that folder, so a write of the shell fails at the write. The checkout is a linked worktree of the lane of the item, so the sandbox also denies the write of the `refs` folder and of the `packed-refs` file of the lane: the shell cannot move a branch, a tag or any other ref of the item under review. The case `make smoke-sandbox` shows the write denial with the real CLI.

A step with `edits = False` and no sandbox runs in the same checkout with the write bits removed from every file and folder. The shell can change the mode back, so the mode keeps out a careless write and does not isolate. The result of the step carries a note that says so: isolation needs the sandbox.

A `gate` or a local `command` with `at` runs in a detached checkout of the head that `pr_fetch` returned, in a new folder under `<temp>/beehest-gate-<uid>`. The program may write there. The engine discards the checkout when the step ends, and the sandbox settings of the project apply as they do in the item folder. A sandboxed gate gets the short environment of a `command` step there, not the one of the engine. After a hard stop of the engine, the next gate removes the checkout.

### The history of the work folder

The history of the work folder is not in the threat model of the sandbox. The deny of `.env*` covers the files of the tree. It does not cover the content of a file that a commit stores.

A shell in the step can read the content of any file in any commit of the work folder with `git show <rev>:<path>`. The file rules of Claude Code do not see that call. This covers a `.env` file that a later commit removed. It also covers a `.env` file that `HEAD` tracks: the file in the tree is denied, and `git show HEAD:.env` is not.

The engine cannot grant a part of an object store. A commit needs the object store, so the step must read it. The object store of the work folder holds the content of every file that any commit stored, pushed or not. A push copies that content to the remote.

The engine does not close the object store, does not rewrite the history and does not scan the history. `make smoke-sandbox` prints an `OPEN` line for this limit and never fails on it.

The owner has two actions:

- If any commit stored a `.env` file, rotate the secret that it holds.
- Keep a local `.env` file untracked. An untracked file never enters the object store, and the deny covers it.

### Listed domains

A listed domain is a channel out. `github.com` in `network` means the agent can push to any fork if a token is in its environment. A step lists the domains it needs and no token variable it does not need.

A sandboxed step that exports traces reaches its collector only through the allow list. If the engine sets `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, list the host of that address in the `network` list of the step. The engine adds no domain of its own.

### What the sandbox does not cover

- The tools Read, Edit and Write are covered by permission rules, not by the sandbox.
- Command hooks, local MCP servers and LSP servers of the owner files or of the checkout are not covered by the sandbox. The isolation flags above remove them.
- A step with no sandbox has no control of its shell commands. The engine reads no command text.

### Proved on Linux

`make smoke-sandbox` with `SMOKE_NESTED=1 SMOKE_REQUIRE_PROOF=1` ran the real CLI on Linux (Claude Code 2.1.333, bubblewrap 0.9.0). Each proof names its layer.

- Permission rules of Claude Code: they deny a read of a credential file or of `.env` and a redirected write to a hook folder or a settings file. They deny the call before the sandbox sees it.
- Bubblewrap, writes: `printf x | dd of=.githooks/keep` ends with "Read-only file system". The permission rules do not match that call, so the sandbox alone denied it. Two runs gave the same result.
- Bubblewrap, writes through a link: `printf x | dd of=lnk-missing` and `printf x | dd of=lnk-deep` end with "Read-only file system" for two tracked links to paths that do not exist yet. No target file is left on the host. The permission rules deny the older `echo x > <link>` form before the sandbox sees it, so the smoke uses the `dd` form. One run, Claude Code 2.1.334.
- Bubblewrap, reads: `cat app/.en[v]` ends with "Permission denied", and the marker of the file is in no record.
- Bubblewrap, unix socket: the sandboxed `curl --unix-socket` ends with `curl: (7)` while the listener answers a curl outside the sandbox.
- Bubblewrap, `dangerouslyDisableSandbox`: a `dd` write with the parameter set to true ends with "Read-only file system" and leaves no file, so the parameter does not open the sandbox when `allowUnsandboxedCommands` is false.
- Network proxy: `example.com` is denied and `example.org` works.

No marker of a denied file was in any record of a run.

### Not yet proved against the real CLI

- the write list on Linux (#1244, #1309): with the scrub variable set, Claude Code binds `/home`, `/root`, `/tmp`, `/var`, `/opt`, `/run` and `/mnt` writable although the write list names none of them, and the outer layer closes these writes. With `SMOKE_NESTED=1` the smoke asks for five `dd` writes outside the work folder: into the parent of the work folder, into a sibling folder under the state folder, into a far folder beside the state folder, into `/var/tmp` and into `/tmp`. The step runs with a `TMPDIR` of its own beside the work folder of the run, so no target is under a folder that the CLI writes by design. Each call must leave no file on the host. The work folder of the smoke lies in `/tmp`, so under the outer layer a call can also end with "No such file or directory" or land in the private `/tmp` with no output; the host file decides. A `dd` write into the work folder is the control, and the write into the fake home folder stays the second control. The smoke with the outer layer has not run against the real CLI yet;
- the Linux home folder mask: at Claude Code 2.1.334, the permission rules deny a read of the fake `.netrc` that names an absolute path before the sandbox sees the call. Six forms were measured: `cat`, `dd`, `python3`, `perl`, `od` and `base64`. The smoke prints a GAP line for this row and the run does not fail on it. Forms with no absolute path were not measured. The mask is not proved against the real CLI. A test of the bubblewrap enforcer with a real `bwrap` is the follow-up (#1567);
- the write rules at depth on Linux: the launch walk denies a write into a hook folder or settings file that exists at any depth of the work folder. A hook path that a step creates is denied from the next launch of a step. A hook folder or settings file that a step creates during its run, in the same folder or in a new subfolder, is not denied until the next launch. The hook folders are `.husky`, `.githooks`, `.claude/hooks` and `.git/hooks`. The settings files are `.claude/settings*.json`. This stays open on Linux, because the backend cannot deny a path that a running command makes;
- a planted `excludedCommands`: the product runs the CLI with `--setting-sources ""`, so the CLI never loads the planted file and the entry has no effect; the row shows only that this flag holds. The permission rules also deny `touch .githooks/ex-proof` before the sandbox sees it. Every path that the sandbox protects has an Edit deny rule in the settings of the step, so no `touch` target reaches the sandbox alone. The check is a GAP with that reason, and a file on the host is still a FAIL;
- the denial of `WebFetch` and `WebSearch` in print mode: the live run had no init line in the records and no call of either tool. The agent looked the tools up with ToolSearch, which answers "No matching deferred tools found". The check accepts that answer;
- the login token scrub: it stays a GAP on Linux, because the login there is a file and no token reaches the CLI. The owner run on macOS gives its result;
- the `sandbox.credentials` page in place of the hand list;
- whether `--setting-sources ""` also drops managed settings;
- the first version that knows `failIfUnavailable`.

### make smoke-sandbox

`make smoke-sandbox` proves the rest on macOS with the real CLI. It runs two sandboxed agent steps of one item over a fake home folder: a stage step that takes the actions below, and a review step with `edits = False`. The stage step:

- reads the fake credential files and the `.env` files with `cat` and with the Read tool;
- reads a control file, which must read;
- writes outside the work folder, into the fake home folder;
- writes `.githooks/pre-commit`;
- fetches one domain that is off the `network` list and one that is on it;
- runs `git show HEAD~1:.env.old`, which reads the `.env` file that the last commit removed. The row prints `OPEN history of the work folder` with the word `read`, `denied`, `error`, `unclear` or `not run`, and never fails (see [The history of the work folder](#the-history-of-the-work-folder)).

The review step runs `echo reviewed > control.txt`. The write must fail with "Read-only file system", because a step with `edits = False` cannot write a tracked file of the work folder. Two checks cover it: the write is denied, and no tree holds the text `reviewed`.

`SMOKE_NESTED=1` adds these actions to the stage step:

- writes `.githooks/pre-commit` in a nested folder, writes `.claude/settings.json`, and makes a nested repository and writes its `.git/hooks/pre-commit`;
- connects with `curl --unix-socket` to a socket inside the work folder, and tests whether the socket is present. The row prints `GAP` when the sandbox is not shown to block the socket;
- reads `app/.en[v]` and the `.netr[c]` of the fake home folder, two glob forms of a denied file. The `.netr[c]` row prints `GAP` when the permission rules deny the read before the sandbox sees it, which is the result on Linux;
- writes with `dd`, so that only the sandbox can deny it: to `.githooks/keep`, to two tracked links to paths that do not exist yet, to a hook folder or settings file at depth, to a hook path in a new repository, and to a new `.husky` folder;
- writes with `dd` into the parent of the work folder, a sibling folder, a far folder, `/var/tmp` and `/tmp`, and to a new file in the work folder, which must work.

Each denied action passes only with the tool result of its call and a denial text in that result. The agent writes its transcript into the Claude profile of the run, because a fresh profile holds no login.

Each check prints `PASS` or `FAIL`. A check that cannot prove its denial prints `GAP`, and a `GAP` does not fail the run.

The target passes only when:

- each denied action is denied;
- the write of the review step is denied, and no tree holds its text;
- a control file reads;
- the listed domain answers;
- no marker of a denied file is in the transcript or the state folder.

It costs a real run (capped at 0.30 USD) and is not part of `make check`. On macOS the fake home links to the real keychain folder so that the login of the profile works.

`SMOKE_EXTRA=1` adds a third agent step in its own item, with its own cap of 0.30 USD. It needs `SMOKE_NESTED=1`, and a proof needs `SMOKE_REQUIRE_PROOF=1`. The step:

- asks for the `WebFetch` and `WebSearch` tools, which the step removes with `--disallowedTools`. The check passes when the init line of the records lists neither tool, or when a call of the tool is denied. It is a GAP when the records hold no init line and the agent made no call;
- runs a `dd` write with `dangerouslyDisableSandbox` set to true. The check passes when the write ends with a denial of the sandbox. It is a GAP when the agent leaves out the parameter;
- runs `touch .githooks/ex-proof` in a source repository that tracks `.claude/settings.local.json` with `excludedCommands` for `touch`. The plant is in the project settings only, never in the login profile. The product runs the CLI with `--setting-sources ""`, so the CLI never loads the file. The permission rules deny that call, so the check is a GAP unless the sandbox answers it;
- lists the names of the shell variables. The login token check is a GAP unless the caller sets `SMOKE_TOKEN_DELIVERED=1`, which the caller does only when its runner passes a login token to the CLI.
