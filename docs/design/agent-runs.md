# Agent runs and lane papers

Part of the [beehest architecture](../architecture.md).

An `agent` step starts one AI coding CLI through an adapter, feeds it the prompt and reads the calls it makes. The sandbox confines the shell commands of the agent. The engine reads no text of a shell command. The setting `allow_paths` limits which files a step may change. The lane paper checks live in the remediation tools.

## Agent runs

### Adapters

- `agent` holds the runner and the `Adapter` contract.
- An adapter supplies the profile of one CLI (binary, fixed arguments, login variables) and reads its output stream.
- The profile also says how the CLI takes a message while it runs, if it can. Only Claude Code does (see [Talk to a running agent](durable-loop.md#talk-to-a-running-agent)).
- `agent/claude`, `agent/codex`, `agent/gemini` and `agent/opencode` are the adapters. Each other agent is its own package. OpenCode and Gemini have no sandbox form for the plan, so the runner starts the whole process under the enforcer of the project.
- `cmd/beehest` holds the table that maps an agent name to the constructor of its adapter. It puts the adapter in the `Spec` of each run. A run with no adapter does not start.
- `agent/agenttest` is the conformance suite. It starts a fake CLI and checks the profile, the arguments and the call reader of an adapter. For an adapter with a server of its own, it also checks each call of the server. Every new adapter calls it from its tests.

### Time limits of a step

The keys `timeout` and `idle_timeout` of the `agent` call take a duration text, such as `"90s"` or `"10m"`. `beehest check workflow` refuses any other text.

- `timeout` limits the whole run. The Go module download before a sandboxed step does not count against it (see [sandbox.md](sandbox.md#the-go-module-cache)).
- `idle_timeout` limits the time with no output. Each write of the CLI to its standard output or its standard error starts the time again.
- A key that is left out, an empty text, or a duration of 0 or less sets no limit of that kind. Codex and OpenCode are the exceptions: a step that sets neither `timeout` nor `idle_timeout` has a total limit of one hour. With an `idle_timeout` and no `timeout`, there is no total limit: only the time with no output ends the step, so a step that prints for ever does not end. Set `timeout` too to bound it.
- A run that a limit ends has the outcome `timed-out` or `idle`. The step fails with an error that names the outcome, the item, the value of the limit and the key that raises it, and the item stops.
- The key `timeout_as_stop = True` of the `agent` call changes that for one call. A run that a limit ends is then a result with the output `stop` `timeout`, and the step does not fail. The default is false, so a call that does not ask gets the error.

### Subagents of a step

An agent step starts no subagent. The key `subagents = True` of the `agent` call changes that for one step. The default is false, and it holds for each workflow, also for one that was written before the key existed. A child run, a resumed step and a replacement step use the value of their own call.

The switch is a setting of the agent CLI, so each adapter has its own:

- **Claude Code.** `--disallowedTools` removes `Agent`, `Task` and `Workflow`. `CLAUDE_CODE_DISABLE_BUNDLED_SKILLS=1` turns off the skills that ship with Claude Code, because `/code-review` starts a subagent even with those tools removed. A prompt that starts with `/code-review` then reaches the model as plain text. A skill with `context: fork` in its frontmatter runs in a subagent by itself, so a step that loads one does not start. The note names the skill and the key.
- **Codex.** `-c agents.enabled=false -c features.multi_agent_v2=false` turns both subagent features off. These arguments win over the `config.toml` of the login.
- **Gemini.** A policy file in the run folder denies the tool `invoke_agent`, and `--admin-policy` passes it. The rule holds in every approval mode. Gemini ignores that flag on a machine whose system policy folder holds a policy, so on such a machine the step does not start. The note names the folder.
- **OpenCode.** The config of the run denies the permissions `task` and `subagent`, at the top level and for the agent `build`. The limit that stays: a config that sets `default_agent` to another agent, and allows `task` for that agent, opens the subagents again in a step with no sandbox. OpenCode 2.5.1 also keeps its automation tools, which can send a prompt at a later time: the denial does not take them away.

The switch for Codex comes from its source, and no run of the real CLI proves it (#1790). `make test-real-tools` proves the switch for Gemini.

A shell command of a step can still start another agent CLI. The switch covers the tools of the agent only.

Some caps do not see the work of a subagent, so a step with `subagents = True` can pass them:

| Agent | Caps that miss the work of a subagent |
|---|---|
| Claude Code | the context cap |
| OpenCode | the turn cap and the cost cap |
| Codex | not tested |
| Gemini | not tested |

`beehest check workflow` prints a note for each such step. The token count of a Claude Code step is the sum over all models and all turns of its run, with the subagents. A run has more than one turn when [a message of a person](durable-loop.md#talk-to-a-running-agent) arrives as a turn ends.

#### Subagents of a step with no edits

A step with `edits = False` and `subagents = True` starts on Codex and Gemini only. There a subagent works under the same denial as the step: Codex copies the read-only sandbox of the step to the subagent, and Gemini applies its plan mode to the whole run. This comes from their source too, and no run of the real CLI proves it (#1790).

On Claude Code and OpenCode the step does not start, because a subagent takes its permission to edit from its own config. An agent of the project with `permissionMode: acceptEdits` edited a file in a run of Claude Code 2.1.355 that had no permission to edit. `beehest run` and `beehest check workflow --project` refuse such a call before any step runs, if the call names its runner as a text.

### The OpenCode adapter and its limits

The adapter starts `opencode run --format json` and reads its event stream. The prompt goes on stdin; no message argument follows `run`. The adapter never passes `--auto`, so on OpenCode 1.x a file tool that reaches outside the work folder stays refused. This holds for 1.x only. On OpenCode 2.x, do not rely on the file tools to stay in the work folder: give the step a sandbox, or set the permission rule `external_directory` to `ask` or `deny`. The launch allows the folder of the output file of the step in the config of the run (`OPENCODE_CONFIG_CONTENT`, `external_directory`), so that folder stays open also where the rules refuse or ask. OpenCode 2.x does not read the variable `OPENCODE_PERMISSION`.

A step with `edits = False` gets the permissions `edit`, `task` and `subagent` as `deny` in the same config, at the top level and for the agent `build`. The subagents are off because a subagent has the permission of its own config, which can allow the edits. The config also sets `default_agent` to `build`, so such a step does not run another default agent that the project names. The denial removes the edit tools of OpenCode. It does not stop the shell, an MCP tool or a custom tool of the project from writing a file.

The denial takes the write tool away too, so the shell writes the output file of such a step. The launch adds the exact shell command to the end of the prompt, with the path of the file and `{}` in the place of the JSON. The recorded prompt does not hold this text. The config does not allow the edit tool for the output file alone: in OpenCode 1.19.5 such a rule does not open that file, and a pattern in the config of the project then opens other files.

One limit stays for OpenCode 1.x in a step with no sandbox. If the config of the project gives the agent `build` a permission `edit` and, after it, the permission `"*": "allow"`, the edits are open again. OpenCode 2.x keeps the denial.

A step author must know these limits:

- **Supported versions.** The adapter supports OpenCode from 1.19.5 up to but not including 3.0.0. The tests hold a recording of 1.19.5 and one of 2.2.5. The runner reads `opencode --version` before every run. In a step with a sandbox, the version call runs under the enforcer of the step, with no network. A version outside the range, or one that it cannot read, stops the step before it starts, and the note names the range.
- **OpenCode 2.x runs with a private server.** From 2.0.0 the runner picks a free port P on 127.0.0.1, starts `opencode serve --port P --hostname 127.0.0.1` itself, waits until the server prints its listen line (`server listening on http://127.0.0.1:P`) on its stdout, and runs the step with `--server http://127.0.0.1:P`. The server stops with the step. Without a server of its own, OpenCode 2.x sends the run to a shared background service, and a service that another process holds on its port makes the run fail. In a step with a sandbox, the server runs under the enforcer of the step, and the plan opens bind and connect on port P only (see [sandbox.md](sandbox.md#opencode-and-its-own-server)). A server that exits before it listens ends the step with its exit code, and the note carries its error line. If that code is 0, the step reads as not started, and the note says why. A server whose port another program took starts again on a new port, on three ports in all. The 2.x line names the shell tool `shell`.
- **OpenCode 2.x waits for its commands in the background.** A shell command goes to the background when the agent asks for it, or when it passes its own time limit. When the turn of the agent is over, `opencode run` prints a `background_wait` line and stays open until each such command ends, and then wakes the agent. A command that never ends would hold the step open. So the runner looks for a step that has its answer. All of these must hold for 5 minutes with no new output line: the last turn ended with no error and no later model call started, the agent put a command in the background, and each output file holds a JSON object that is newer than the last command that went to the background. Then the runner asks the server of the step for its open work, because OpenCode prints nothing while a model that a command woke is silent, or while a subagent works. It reads the jobs in the background first (`opencode api GET /api/experimental/job --server <url>`) and then the sessions that work (`opencode api GET /api/session/active --server <url>`). A job that ends wakes its session a moment later. For that moment both answers can be clear, so the runner asks twice. The sessions alone are not enough, because OpenCode names no session while a subagent waits for a command of its own. If no session works, and each job that is not over is a command that this agent put in the background, the runner asks again after 5 seconds. If the second answer says the same, the runner ends the step with exit code 0 and its cost. If one answer names other work, the step goes on and the 5 minutes start again. The same holds if there is no answer in 30 seconds or an answer of another form, and the log of the step then says once why. OpenCode marks the route of the jobs as experimental, so a new version can bring this case. The server of the step ends with it, and its commands with it: a command can lead a group below another group, and the kill reaches all levels. The result carries a note. In every other case the step waits, because the agent can still need the work: with no output file, with an older one, or with no declared `outputs`. An answer that a command moves into place with `mv` keeps its old time, so it can count as older. Then only `timeout` and `idle_timeout` end the step. They also end a step whose subagent put a command in the background that never ends: the runner cannot know whether the subagent still needs it. A limit that comes within the 5 minutes ends the step first. **An early answer.** An agent can write an answer and then end its turn to wait for a command. A command that ends within the 5 minutes wakes the agent, and the later answer counts. A command that runs longer does not change the answer. OpenCode 1.19.5 stops a command that passes its time limit and does not wait.
- **A resumed OpenCode 2.x step names its earlier session.** A step with `resume =` runs with `--server <url> --session <id>`. On 2.2.5, `opencode session list --standalone` and `opencode session export <id> --standalone` returned a session that an earlier run had stored, so the private server reads the stored sessions. No resumed model run was made, so it is not proven that a resumed step sees the earlier messages. The help text of 2.2.5 says that `--session` creates the session when it does not exist, so a wrong id starts a new session with no error.
- **No skill proof.** OpenCode reports no skill calls, so the result field `skills` of its steps is an empty list. The fact `runners.<name>.loads_skills` of `facts()` is false for such a runner, because OpenCode has no skill-load line. A step with the `skill` keyword does not start on it.
- **A confined step reads one config file of the runner.** The run copies `opencode/opencode.json` from the `config_dir` of the runner, when the file exists, into its own login folder, and OpenCode reads it as its global config. A provider block in it, such as a local model server, works inside the sandbox: the plan opens the port of that server and no other port of the machine (see [sandbox.md](sandbox.md#opencode-1x-and-a-model-on-this-machine)). The run reads no other file of `~/.config`, and the config of the project stays closed. `opencode/auth.json` is copied the same way, and a runner with no login (a local model) starts without it.
- **A confined step reads no `.opencode` folder of the home folder.** OpenCode 1.19.5 reads that folder and stops when the sandbox refuses the read. The run sets `OPENCODE_TEST_HOME` to its own login folder, so OpenCode takes that folder as the home folder. The shell of the run keeps `HOME`.
- **A work folder behind a link is open in both spellings.** OpenCode takes the target of the link as the work folder. The config of the run also allows the path that goes through the link. For such a folder, this list replaces an `external_directory` setting that allows each folder.
- **A lost run resumes when OpenCode holds its session.** OpenCode keeps all sessions in one database and has no file for one session. The transcript path in the step output names a path that no file holds. Before a resume, the engine asks OpenCode with its export command (`opencode export <id>` before 2.0.0, `opencode session export <id> --standalone` from 2.0.0) in the `config_dir` of the runner and the work folder of the step. The question runs with the same environment as a run of the step, so it reads the store that the run wrote. Exit code 0 resumes the session. Any other answer, a missing store, a failed query or a call that takes longer than 10 seconds starts the step again from its note. OpenCode 2.x creates an empty session for an unknown id, so a lost run never resumes without this answer. The `resume` keyword of a step is not a lost run, and it passes `--session` as before. The question is two calls of OpenCode, the version and the export, and it costs about one second. In a step with a sandbox, both calls run under the enforcer of the step, with no network and no write path beyond a run folder of their own. A step with a sandbox keeps its store in the folder of the run, which the engine removes, so a lost sandboxed step starts again from its note.
- **Subagent sessions are not counted.** The calls and the cost of a subagent session of OpenCode do not reach the output stream of the parent run, so the turn cap and the cost cap do not count them. This is from a read of the source of OpenCode 1.19.5.
- **The turn cap is one call late.** OpenCode shows a tool call on its output when the call ends, so the runner counts a shell call after it ran.
- **The cost cap is checked on finished steps.** A run can pass the cap by the cost of one step.
- **A run with no `timeout` and no `idle_timeout` ends after one hour.**
- **OpenCode prints nothing while the model thinks.** A healthy step with a local model was silent for 18 minutes in one turn, and it worked for almost two hours. Set an `idle_timeout` well above the longest turn of the model.
- **No usage report.** OpenCode reports no usage, so no usage cap applies to its runners, and the doctor makes no login check for them.
- **The record names the runner and the model.** The render record of an agent step holds `label` (the free label of the call, left out when empty), `login` (the named runner, or the login that the pool picked) and `model` (the model that the step sets). The engine writes it before the agent starts, so `beehest status <run id>` and `beehest status <run id> --json` show all three on the step line while the step runs and after it fails, and `beehest status --item <item>` lists a running or failed lane with them. The dry run prints them in the render record. The engine reads both fields for display only, so a record without them replays as before.

### The Codex adapter and its limits

The adapter starts `codex exec --json` and reads its event stream. The prompt goes on stdin. A resumed step runs `codex exec ... resume <id>`.

A step author must know these limits:

- **Supported versions.** The adapter supports Codex from 0.173.0 up to but not including 0.174.0. The runner reads `codex --version` before every run, and a version outside the range does not start.
- **The native sandbox always applies.** A step that edits runs with `--sandbox workspace-write`, and a step with `edits = False` runs with `--sandbox read-only`. The sandbox plan of beehest has no form in the Codex sandbox, so a step with a sandbox does not start. Set `sandbox = "off"` in the project to run it.
- **The answer of a step with `edits = False` carries its outputs.** The read-only sandbox of Codex ignores the folder that `--add-dir` names, so the step cannot write its output file. The prompt of a step that also declares `outputs` ends with a request for the JSON object, alone on the last line of the answer. The runner writes that line to the output file. If the last line is no JSON object, the runner writes nothing, and the step fails with the error for a missing output file. A JSON object alone on the last line is the answer of the step, also when the agent only quotes it there. The limit of the sandbox comes from the source of Codex 0.173.0, and no run of the real CLI proves it.
- **The sandbox needs bubblewrap on Linux.** Codex needs an unprivileged user and network namespace. On a host with `kernel.apparmor_restrict_unprivileged_userns=1` (Ubuntu 24.04 and later), every shell command of the step exits with code 1 and the message `bwrap: loopback: Failed RTM_NEWADDR`. Set that kernel setting to 0, or add an AppArmor profile for bubblewrap.
- **A call that the sandbox denies has no record.** The output stream holds an item for a call only when the call starts. The turn cap counts started calls, and the field `refused` of the record stays empty. The model gets the reason of the refusal.
- **Tokens, no dollars.** Codex reports the tokens of the whole thread, not of one run. A step that starts a new thread counts only that thread. A step that resumes a thread counts the tokens of that run only. When the run starts, beehest reads the last `token_count` total of the rollout file of the thread, and the run counts its total less that one. This holds for a step with the `resume` keyword and for a step that resumes after a lost run, also after an engine restart. A rollout file that is missing, or that holds no total, gives a start of 0, so the run counts what Codex reports. A provider limit never stops a Codex run, because the adapter reports none. A cost cap refuses the run.
- **No skill proof.** The profile has no skill line, so a step with the `skill` keyword does not start on Codex.
- **A lost run resumes when the session file exists.** The transcript path of a session is its rollout file, which Codex writes in a folder by date under `sessions` in the login folder. Beehest finds the file by the session id. If no file has that id (a cleaned login folder, another login), the run starts again with the note. A step with the `resume` keyword still resumes the session that the keyword names.
- **A run with no `timeout` and no `idle_timeout` ends after one hour.**
- **Not proven with a hosted model.** The recorded output comes from the real binary against a scripted endpoint. A run with a hosted model is owed until a login exists.

### The Gemini adapter and its limits

The adapter starts `gemini --output-format stream-json` and reads its event stream. The prompt goes on stdin. A resumed step runs `gemini --resume <id>`. The adapter supports the Gemini CLI from 0.72.0 up to but not including 0.73.0. The runner reads `gemini --version` before every run, and a version outside the range does not start.

A step author must know these limits:

- **The `config_dir` of a runner is the folder that holds `.gemini`.** beehest sets `GEMINI_CLI_HOME` to it. A runner with no `config_dir` uses the home folder, so the login is in `~/.gemini`. A runner with `config_dir = "~/gemini-work"` has its login in `~/gemini-work/.gemini`. The credential list of the sandbox names that login folder, not the `config_dir`.
- **The enforcer is the sandbox.** A step that edits runs with `--approval-mode yolo`, and a step with `edits = False` runs with `--approval-mode plan`. The sandbox plan of beehest has no form in the Gemini sandbox, which is a container on Linux. A step with a sandbox runs the whole CLI under the enforcer of the project: Landlock on Linux and Seatbelt on macOS. The enforcer closes writes outside the plan, the login folder of the runner, the credential folders of the owner, and the docker socket. A plain `.env` file of the work folder is closed to the step. One gap is open for a Gemini step: it can write a hook in the `.git/hooks` folder of its work folder (#1477). The Landlock network limits are as `landlock_linux.go` documents: UDP is not limited, and TCP is limited by port only, so a connect to another address on the port of the proxy goes through. The version call (`gemini --version`) runs before each sandboxed step, under the enforcer of the step, with no network. The launch sets `GEMINI_SANDBOX=false`, so a setting of the checkout cannot start the container inside the enforcer.
- **The answer of a step with `edits = False` carries its outputs.** The plan mode of Gemini refuses the shell, and its file tools write only Markdown files in the plans folder of Gemini, so the step cannot write its output file. The prompt of a step that also declares `outputs` ends with a request for the JSON object, alone on the last line of the answer. The runner writes that line to the output file. If the last line is no JSON object, the runner writes nothing, and the step fails with the error for a missing output file. A JSON object alone on the last line is the answer of the step, also when the agent only quotes it there. The limit of the plan mode comes from the source of Gemini 0.72.0, and no run of the real CLI proves it.
- **A confined step has its own login folder.** The engine copies `.gemini/oauth_creds.json` and `.gemini/google_accounts.json` from the `config_dir` of the runner into a folder of the run. Of the settings file of the runner, the run gets the login method (`security.auth.selectedType`) and nothing else, because a settings file can hold a hook. A runner with `base_url` gets the method of its server in place of its own. The folder of the runner is closed to the step. The session store lives for the step only, so a later confined step cannot resume it. A step that resumes a Gemini session runs with `sandbox = "off"`, or starts again with the note. A runner with `base_url` cannot run with no sandbox, so its step starts again with the note.
- **Tokens, no dollars.** Gemini reports the tokens of the process on its result line and no cost, so a cost cap refuses the run. A step that resumes a session counts the tokens of that run only.
- **A runner can name a model server.** With `base_url`, the CLI calls that server with a key and needs no Google sign-in. A Gemini runner with `base_url` needs the sandbox: a step with no sandbox does not start, and a step with a sandbox gets the login method `gemini-api-key` from beehest (see [a model server of your own](sandbox.md#a-model-server-of-your-own)).
- **The final text is the last whole message.** Gemini sends a message in chunks. The adapter joins the chunks, and a tool call starts a new message.
- **No skill proof.** The profile has no skill line, so a step with the `skill` keyword does not start on Gemini.
- **A declared skill keeps its name.** A step that declares a skill does not start when `.gemini/skills` or `.agents/skills` of the work folder holds a skill with the same name, in any case. When one of these folders holds a skill, each skill there and each declared skill must have a plain head, because beehest reads the name from that form only. The first line is `---`. The second line is `name: my-skill`, in letters and digits of any script, `.`, `_`, `-` and single spaces, with no quotes. The third line starts the next key, with no space before it. No other line of the head is a `name:` line, and the line `---` ends the head. The step does not start either when a path there is a link, a pipe or a file over 1 MiB. The note names the file and the form.
- **A sandboxed step trusts its work folder.** Gemini does not run in a folder that it does not trust, so beehest sets `GEMINI_CLI_TRUST_WORKSPACE=true`. A trusted folder can configure the CLI, so a sandboxed step does not start when the work folder holds `.gemini/settings.json`, `.gemini/agents` or `.gemini/commands`, when `.gemini` is no plain folder, or when `.env` or `.gemini/.env` is a link or a pipe. The other files that Gemini reads there, such as `GEMINI.md` and skills, still reach the step. beehest checks the work folder once, before the CLI starts. It does not check `.gemini/policies`, because Gemini 0.72.0 loads no policy from a work folder. Check this again at each new version of Gemini.
- **A lost run starts again.** The adapter returns a transcript path that no file holds, so a step after a lost run starts again with the note.
- **Not proven with a hosted model, and not recorded on a real install.** `make test-real-tools` runs the Gemini binary under the enforcer against a stand-in model. The tests use streams that follow the output types of Gemini 0.72.0. A recording of a real run, and a run with a hosted model, are owed.

### The process of the CLI

The launch of an adapter says how the prompt reaches the CLI. The default is stdin, so the prompt never shows in a process list. Each adapter uses it.

- `argument` puts the prompt in one argument, the last one, after every other argument. It shows in the process list of the machine. The argument limit of the operating system bounds it: a prompt over the limit fails to start, so use `file` for a long prompt. A flag that names the prompt goes last in the arguments of the launch.
- `file` writes the prompt to `beehest-prompt.txt` in the run folder and puts the path in the last argument. The file has mode 0600, the folder has mode 0700, and the runner removes the folder when the run ends.

The launch can also set an end of the prompt: text that the runner puts after the prompt of the step, in each of the three ways.

The launch can also set a prefix: a list of words that the runner puts before the CLI. The first word is a program found on PATH, and each other word is one argument. No shell reads the command line. With a prefix, the runner does not look up the CLI on PATH: the program of the prefix finds it by name. The probe of the version of the CLI runs the prefix, then the CLI, then `--version`. In a step with a sandbox, the probe runs under the enforcer of the step. A run with no prefix looks up the CLI on PATH as before.

The CLI gets an allowlisted environment:

- the path, home, locale, proxy and certificate variables;
- the login folder variables of its runner;
- the token, if one is passed;
- one `TRACEPARENT`, only when `agents.trace_parent` is true;
- with that `TRACEPARENT`, each of these export variables that the engine environment sets to a value: `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_EXPORTER_OTLP_PROTOCOL`, their `OTEL_EXPORTER_OTLP_TRACES_` forms (`ENDPOINT`, `HEADERS`, `PROTOCOL`), `OTEL_RESOURCE_ATTRIBUTES` and `OTEL_SERVICE_NAME`.

The `TRACEPARENT` names the run and the step. The trace id is the first 16 bytes of the SHA-256 of `beehest-trace:` and the run id. The parent span id is the first 8 bytes of the SHA-256 of `beehest-span:`, the run id, `/` and the call name. The flags are `01`. A replay builds the same value. A sandboxed run gets it too. The engine value replaces any `TRACEPARENT` of the caller. The export variables let the CLI send its spans to the collector of the engine. A launch cannot change a variable that the engine sets, and a run with no `TRACEPARENT` gets none. `TRACESTATE`, every other `OTEL_*` variable (such as `OTEL_TRACES_EXPORTER` and `OTEL_SDK_DISABLED`) and the telemetry switches of the caller never reach the CLI, and beehest exports no span: the CLI exports its own. The redactor of the engine holds the value of the two `HEADERS` variables, because they can hold a credential. The CLI still sees the value, so a CLI that writes its environment into a file writes it. A child run has its own run id and so its own trace id. The `command` step gets no trace variable.

No other variable of the caller reaches it. `SSH_AUTH_SOCK` is not on the list, for any step, sandboxed or not, and the usage reader and the `command` step use the same list. If the login folder is missing, the run does not start, because the CLI would create an empty profile there.

The CLI runs in its own process group through `proc`. A total timeout, an idle timeout, the context cap or a cancel of the context kills the group. At one of the first three, a Claude Code from 2.1.346 gets SIGINT first and 5 seconds to write the cost of its run (see [the cost of a stopped step](durable-loop.md#the-cost-of-a-stopped-step)). A cancel kills the group at once. At the turn cap, Claude Code ends by itself. A CLI that stays open only for commands in the background after the agent gave its answer is ended too (see [the OpenCode adapter](#the-opencode-adapter-and-its-limits)). Each write on stdout or stderr resets the idle timeout. When the CLI exits, the group is killed again, so no child outlives the step. On Linux, with `agents.reap_leftovers` true, the CLI also runs in a systemd user scope, outside the sandbox enforcer, and the scope stops when the CLI exits, so a child that called `setsid` dies too. A server that the run starts for the CLI has a process group and a scope of its own, and both end with the run. The first step of an engine starts a test scope, and the answer holds for every agent step and command step of that engine. If the test scope does not start, for example with no systemd user session, no run gets a scope: only the group kill runs, the sandbox stays the same, and the log holds one warning with the cause. If the test scope started and a later scope does not, that run does not start, and the note names the fix: `loginctl enable-linger`, or `agents.reap_leftovers = False`. A scope that does not stop adds a note to the result and does not change the outcome. With the setting false, only the group kill runs. It ends the process group, each group that a child of a member leads, and the groups below these.

Stdout is the transcript. A line writer redacts each line before it reaches the log: the token value, the key of the [model server](sandbox.md#a-model-server-of-your-own) of the runner, the redactor of the engine and anything shaped like an `sk-ant-` key. The redactor of the engine holds the values of the environment variables whose name marks a secret, as the [durable loop](durable-loop.md) describes. A value shorter than 8 bytes is not redacted. A line longer than 16 MiB is dropped, so a secret is never split across two writes. Stderr does not reach the log. It keeps a tail of 4 KiB for the result, redacted in the same way, and the note of a step can repeat it.

### Config values in the error output

For OpenCode, the tail also leaves out the values of the secret keys of the config files: keys whose name holds `key`, `token`, `secret`, `passw`, `auth`, `credential`, `cookie`, `access` or `refresh`, and each value of `headers`, `environment` and `env`. A value shorter than 8 bytes stays. For most config errors, OpenCode prints the text or the values of the config. The tail keeps nothing from the first such line on. One line of beehest stands in its place: it says that OpenCode does not accept its config, and it names the command that shows the full message. beehest reads the config files of the work folder with no link followed, so a step does not start when one of them is a link, a pipe or larger than 1 MiB.

A password inside a URL stays, and so does the value of a key with another name. With no sandbox and no git repository, OpenCode also reads configs in the parent folders of the work folder. beehest does not read those, so it does not know their secret values.

### Permission flags of the Claude adapter

The Claude adapter starts each step with `--allowedTools Bash`. It adds `--permission-mode acceptEdits` unless the step sets `edits = False`. A sandboxed run forces the mode `default` from CLI 2.1.329, so its settings open the work folder by an allow rule instead (see [The edit rule of the work folder](sandbox.md#the-edit-rule-of-the-work-folder)).

Print mode cannot ask for permission. Without these flags, Claude Code refuses a file edit and a shell command ("Claude requested permissions to write to ..., but you haven't granted it yet"), and an implement step can do no work. Sources:

- cli-reference, of the permission flag: "Begin in a specified permission mode ... Overrides `defaultMode` from settings files."
- permission-modes: "`acceptEdits` mode lets Claude create and edit files in your working directory without prompting."
- cli-reference, of `--allowedTools`: "Tools that execute without prompting for permission".

A file tool that writes outside the work folder still prompts, so the print run refuses it.

The `edits` key of the `agent` call is `True` by default. A step with `edits = False` starts without the permission flag, so Claude Code refuses each file edit of the step. Shell commands stay allowed. The plan, review and design steps of the examples set `edits = False`. In a project with a repository, such a step runs in a fresh checkout of the head of the item, or of the fetched pull request that `at` names, which the sandbox denies for write and the engine discards when the step ends (see [Branches of a linked work tree](sandbox.md#branches-of-a-linked-work-tree)).

`--allowedTools` stands in for `permissions.allow` in the settings JSON. It adds no second `--settings` flag next to the one of the sandbox. The prompt is on stdin, so the list of the flag takes no prompt.

### The limit of acceptEdits

The fence of `acceptEdits` covers the file tools only. No rule limits the paths of a Bash command. A shell command can write outside the work folder, because Claude Code checks redirects and `tee` against the work folders and not "arbitrary subprocesses that read or write files indirectly".

The sandbox closes this gap. A step with a sandbox runs the shell under a read-only root with only the plan paths writable, so a write outside the plan fails at the write (see [the sandbox](sandbox.md)). A step with no sandbox has no control of its shell commands (see [The sandbox is on by default](trust.md#the-sandbox-is-on-by-default)).

### How the adapter reads the calls

The adapter reads the calls from the stream-json lines on stdout, which the runner already reads. It does not read the session file on disk. The session path stays in the result as a reference: for Codex it is the rollout file of the session, or a path that no file holds when the file does not exist. The only check on the file is whether it exists, before a lost step resumes its session (see "The saved session" in durable-loop.md).

The tap gives each new session id to the request at the line that holds it, so the engine saves the id while the run goes on.

- A Skill call counts in a `tool_use` block of an assistant line.
- A Bash call counts at any depth of a line.
- A call of a sub-agent counts too. Claude Code forwards the `tool_use` blocks of sub-agents in the stream; they carry `parent_tool_use_id`.

The entries that the adapter reads go to the durable stream `agent` of the phase, redacted. The workflow builtin `stream` reads that stream for a child run, with the reader of `beehest status --follow` (see [`stream`](workflow-files.md#stream)).

The shape is the one of the Claude Code headless page (https://code.claude.com/docs/en/headless).
### How the adapter reads a provider limit

A rate limit or a spend limit of the provider ends a run with the outcome `limited`, not as a failed run. The adapter reads the limit from the stream, as the CLI reports it:

- A `rate_limit_event` line with `rate_limit_info.status` set to `rejected` is a limit. The status `allowed` or `allowed_warning` is no limit.
- A rejected status with `isUsingOverage` set to true is no limit. Paid overage serves the request, and the CLI keeps working.
- The limit is a spend limit only when paid overage was available and is now refused: `overageStatus` is `rejected` and `overageDisabledReason` is `out_of_credits` or `org_level_disabled_until` (a spend cap). Any other reason, such as `overage_not_provisioned`, or no reason, means the account had no paid overage to refuse, so the limit is a rate limit with the plan reset time.
- `rateLimitType` names the window. `resetsAt` is the reset time in Unix seconds. A spend limit resets at the earlier of `resetsAt` and `overageResetsAt`, because either reset lets work start again.
- An assistant line with `error` set to `rate_limit` is read like a `rate_limit_event`: its kind, window and reset time come from the `rate_limit_info` of its `api_error_params`, by the rules above. A line with no usable `rate_limit_info` is a rate limit with no window and no reset time, unless it says that the provider is overloaded: its `api_error` is `overloaded`, or its text says that the model "is experiencing high load". That line is an overload, a limit of the kind `overload` with no reset time, and the step waits a backoff for it (see [Provider limits](durable-loop.md#provider-limits)).

The runner keeps the first limit of the run. The run is limited only if the run did not go on to a result line with no error: a success or a cap after the limit means the CLI took more work. A limited run keeps its session, its message and its violations, whatever the exit code. Its note names the limit and the reset time. A run that timed out or was canceled keeps that outcome.

#### A refusal that no wait cures

Some refusals do not end at a reset time. The adapter reports such a line as a denial with a reason, not as a limit. The adapter tests the pause before the credits, as the CLI does.

- A pause of the organization: `dailyCapPaused` is true on a rejected `rate_limit_event`, or in `api_error_params.rate_limit_info` of an assistant `rate_limit` line (the CLI writes that line with `api_error` set to `usage_limit_reached`). A pause carries the `overageDisabledReason` of a spend cap, so the flag is what tells the two apart. The CLI tells the user to contact support.
- Usage credits are required: a rejected `rate_limit_event` has `errorCode` set to `credits_required` and `rateLimitType` missing or set to `overage`. This is the test of the CLI. The same holds for an assistant `rate_limit` line whose `api_error` is `long_context_credits_required` or `model_requires_usage_credits`. A wait buys no credits.

The runner keeps the first denial of the run. A denied run fails, even when an earlier line reported a limit, and it waits for no reset. The reason is a note of the result, after the note of the runner. A run that exited with code 0 fails with an error that names the reason. As for a limit, a denial counts only if the run did not go on to a result line with no error, and a run that timed out or was canceled keeps that outcome.

#### The limit of an OpenCode provider

OpenCode calls the provider of the user, and it retries a refused call by itself. When it gives up, it prints an `error` line and ends. The adapter reads the limit from that line. The kind of the limit is `provider`.

- OpenCode 2.x names the refusal in `error.type`: `provider.rate-limit`, `provider.quota`, `provider.free-limit`, `provider.chatgpt-limit` or `provider.chatgpt-workspace-limit`. The HTTP status is in `error.status`.
- OpenCode 1.x gives the HTTP status in `error.data.statusCode`. The status 429 or 402 is a limit in both versions.
- The status 503 or 529 is an overload when the provider names no time.
- `retryAfterMs` is the wait that the provider asks for. It counts from the `timestamp` of the line. A wait under one minute or over 31 days counts as no reset time. OpenCode 1.x shortens a longer wait to 24.9 days.

OpenCode also waits when the provider names a time in `retry-after`: 1.x waits the whole time and prints nothing, and 2.x waits up to 15 minutes before each of ten tries. The time limit of the step would run out. So each step loads a small plugin from its run folder (`limits/index.js`). For a limit, the plugin ends a wait of one minute or more, OpenCode prints the `error` line, and beehest waits in its place. In 1.x the plugin listens to the event `session.status` and prints the line itself. In 2.x it uses the session hook `retry`. The plugins of the user still load.

The type and the status of the refusal decide what is a limit, never the length of the wait. A server error (500) can name a long wait too. The plugin then shortens the wait, so OpenCode does its usual retries and the step fails. In 2.x the hook sets a wait of 10 seconds. The event of 1.x has no status, so there the plugin wraps `fetch` in the process of OpenCode and removes the `retry-after` headers from such an answer. A wait under one minute stays as the provider asked.

OpenCode 1.x installs its npm package `@opencode-ai/plugin` into each of its config folders, also with no plugin in the config. With a plugin, a run waits for the end of that install before its first call. A folder that already holds the package adds no wait. A new folder does: the config folder at the first run, and the `.opencode` folder of a new work tree. The npm registry sets the length of that wait. A step with a sandbox starts with a new folder each time. beehest puts a `node_modules` folder and a `package-lock.json` that lists the package into it, so OpenCode starts no install there.

| Refusal | What the step does |
|---|---|
| Short rate limit | OpenCode retries, 1.x five times and 2.x ten times. That takes 70 to 90 seconds when the provider names no time. After that the step takes the backoff. 2.x does not retry a used-up quota. |
| Limit with a reset time | Waits until that time, then runs again: in the same session, or in a new session with a note when the step has a sandbox. |
| Quota with no reset time | Takes the backoff, then fails and names the limit, the words of the provider and `beehest resume`. |
| Wrong key (401) | Fails at once with the error of OpenCode. |
| Provider overloaded (503, 529) | Takes the backoff of an overload. |
| Server down (no connection, 500) | OpenCode retries, then the step fails with the error of OpenCode. |
| Server error (500) that names a wait | The same, in 1.x and in 2.x. A wait of one minute or more is shortened, so the step does not wait for it. |
| Slow model | Is no limit. Only `timeout` and `idle_timeout` end the step. |

The words of the provider are foreign text. beehest puts them on one line in quotes, cuts them at 300 characters, and removes the characters that do not print (such as terminal codes), the secrets of the run, the secret values of the config files (see [Config values in the error output](#config-values-in-the-error-output)) and the user and password of an address. Any other error that OpenCode or another agent reports also stays on one line and loses the same characters, secrets, values and logins. It is not cut.

### The violations of a step

The output `violations` of an `agent` step lists the changes that a read-only step made. After a call with `edits = False`, the engine compares the folder with its start. A moved HEAD or a changed tracked file is one line. A step with `edits = True` has no such line.

- The output holds at most 20 lines. Then one line gives the number left out.
- The output is empty when the run is clean.
- A line does not fail the step. The workflow reads `agent.<name>.violations`, for example in the `until` of a loop.
- The phase of the agent is a recorded step, so a replay reads the recorded lines and checks nothing again.

The engine reads no text of a shell command. The sandbox confines each command, whatever its form (see [The sandbox of an agent step](sandbox.md)). A step with no sandbox has no control of its shell commands (see [The sandbox is on by default](trust.md#the-sandbox-is-on-by-default)).

### The setting allow_paths

The setting `allow_paths` of an `agent` step is a list of globs, for a lane that may change only some files, such as papers or design files. An empty list, an empty entry, an absolute path, a path with a `..` part and a pattern that does not parse are refused, and the message names the pattern. The `..` check reads each brace choice, so `{docs,..}/x` is refused like `../x`. The function `before_review` of the remediation example reads its `allow` list with the same code.

At the start, the step records in the recorded `/start` step:

- the commit at its start;
- a snapshot of the untracked and ignored files already in the folder. Each file carries its size and modification time. A folder of a known build cache (the names are in `isBuildCache` in `internal/flow/pathscope.go`) is one entry, so a step may write in it.

A resume keeps the snapshot of the first start.

After the run, the step names each path that the item folder changed since then:

- committed changes;
- uncommitted changes of tracked files;
- every new untracked or ignored file;
- every untracked or ignored file that is gone;
- every untracked or ignored file whose size or time changed.

A file that was already there and is unchanged does not fail the step. The diff runs with no rename detection, so a rename lists the old path as well as the new path. Every path is relative to the root of the repository, also when the item folder is a subdirectory.

A path that no glob matches fails the step, and the message names each such path. A file that came from the base is the one exception.

#### Files that came from the base

An agent can merge the base into its branch, or rebase on it. The files of the base then differ from the start of the step, but the agent did not change them. When the step made commits, the engine compares the start, the head and the base that each one holds:

- A path passes when the file at the head is the file of the newer base, and the file at the start was the file of the older base.
- A path that the agent changed fails. This holds also for a change inside a merge commit, and for a commit that copies the message and the author of a commit of the base.
- A path whose change in the base the agent dropped fails, such as a merge that keeps the old file. The item would take that change out of the base when it lands.
- An uncommitted change never passes.
- A file that the item and the base both changed fails, also when git merged it cleanly. So does a file of a base whose history was rewritten. The engine cannot tell these from a change of the agent. For a file that both changed, merge the base into the branch of the item by hand, then run the item again.

The bases are the base of the item and each base that the run fetched with `base_fetch`.

The comparison runs in the push repository `<state>/push/<project>.git`, which no agent can write. The engine copies the commits of the item there, fetches each base from the remote, and lists the changed paths there. Nothing in the clone of the item decides the list. The step fails, and the message says why, when the engine cannot copy or fetch, and when the commits hold lines of the base that have no single common commit. When the engine commits the changes of a step, it checks that commit in the same way before the step records it. A step with no commit copies and fetches nothing.

The globs use the `github.com/bmatcuk/doublestar/v4` dialect: `*` and `?` stop at a slash, `**` crosses it and also matches zero folders, and a leading `./` is dropped. A glob that does not parse is refused. An empty list is refused: leave the keyword out to turn the check off.

A step with no `allow_paths` records no extra step, so no module version moves.

Not seen:

- a write inside a known build cache folder that was already there at the start;
- a rewrite of a file that restores its size and its modification time;
- a write outside the repository, such as a sibling checkout; the sandbox is the layer for that (see the sandbox design);
- an untracked file inside a submodule;
- a write outside the tree through a symbolic link inside the globs; git cannot see that write.

The scope check reads git listings, so it sees changes inside the repository only. The step sandbox blocks the writes outside the repository that it does not see. The sandbox is on by default: a sandboxed step writes only in its work folder, its own temporary folder and the shared git directory, so a write outside the repository fails with a permission error. With `sandbox = "off"`, no layer blocks such a write.

### The setting data

The setting `data` of an `agent` step is a dict of values that the agent reads from a file, not from the prompt. A large record, such as a list of reds or of pull requests, then costs no prompt text.

- The call encodes the dict once to JSON, with the encoder of the Starlark JSON library. The `/render` step records the text and the path `<state>/inputs/<item>.<step>/data.json`, a folder of its own in the inputs folder.
- The phase writes the file, mode 0600, from the recorded text before each start of the agent. The phase derives the path from the state folder of the engine, the item and the step, and the phase input carries no path. A replay writes the same bytes to the same path. The value is as fresh as the step that read it, never a read at the start of the agent.
- The prompt names the file as `{{ .data_file }}`. A step with no `data` gets no file and an empty `data_file`.
- A value that is not a dict is refused, by the run and by `beehest check workflow`.

The prompt tells the agent to read the file with the shell and to refuse when the file is missing. The sandbox reads this one file: see [the sandbox](sandbox.md#the-data-file).

## Shell reader

### check/shell

`check/shell` reads shell text with the `mvdan.cc/sh/v3` parser. The engine uses it for one task: the screen of the `run` text of a CI step in `beehest check gate-list`. No agent step reads shell text.

## Lane papers

### Where the checks live

The engine has one check package: `check/shell`, for the CI step screen of `gate-list`. The other checks are not part of the engine:

| Check | Run by |
|---|---|
| The gate list derive | `beehest check gate-list` |
| The report check | `remedy report` |
| The handoff check | `remedy handoff` |
| The author check | `remedy authors` |
| The spend tables | `remedy spend` |

They live in `examples/remediation/tools/gate`, `examples/remediation/tools/papers` and `examples/remediation/tools/transcript`. See [Remediation tools](merge.md#remediation-tools).

- Each keeps its own copy of the small text helpers it uses. They share only the `Refusal` type of `examples/remediation/tools/check`.
- The package `papers` reads the context of a lane through `transcript.LaneContext` of the tools.
- Each check returns its lines and a verdict, or an error that is a `Refusal` when it cannot run. A refusal carries the lines found before it stopped.
- `Report` and `Authors` cannot refuse. `Authors` returns the exit code, because its two refusals (2 and 3) differ.

### The lane report

The lane report has four sections: Claims, Hunks, Inputs, Siblings. Each is a table with a fixed column count. A section with nothing to list has one `none: <reason>` row. A claim names the head commit it was verified at. The report says that no background command is left.

The names of the columns stand in one place, next to the check. The same place makes the text of the format, and each prompt that asks for a lane report holds that text. A test compares them. A finding about a table names the columns that the check wants.

### The handoff file

The handoff file of a lane that stops early states the regressions so far and the lane context. A handoff written between a launch and its read is refused.

### The burn record

The burn record reads the transcript of the orchestrator. It counts the main thread calls for each hour and the token count of each lane notice.

- A token count prints as the transcript wrote it, whole or fractional.
- The lane cap comes from the `--cap` flag of `remedy spend`, else 150000. The tool reads no environment variable.
- An empty cap is refused. A cap above the integer range is the largest cap.
- A text that is not UTF-8 gets one replacement mark for each cut multi-byte sequence and one for each other bad byte.
- A transcript line whose `message` or `usage` is not an object is skipped, and so is a line with `NaN` or `Infinity`.
- A transcript key matches by exact case.

### The glob dialect

The globs of [`allow_paths`](#the-setting-allow_paths) use the `github.com/bmatcuk/doublestar/v4` dialect. A pattern has three forms that `fnmatch` does not have:

- `[!x]` and `[^x]` negate a set.
- `{a,b}` chooses between patterns, so a literal brace is `\{` or `\}`.
- `\` escapes the next character, so a literal backslash is `\\` and `\*` is a literal star.

A pattern that does not parse is a refusal that names the pattern. Examples are an unclosed `[` or `{`, a lone `[!` and a trailing `\`.

### The author check

The author check compares the address of a commit with the address of the account. A login with no linked account and a foreign address is refused as well.

### The gate list

The gate list is a Markdown file. Its `## Gate steps` section holds one row for each step.

`beehest check gate-list [--steps <name>]... [--map <json>] <ci-file>...` derives the steps from the CI workflow files: one step for each run step of each job, named `<job>:<step name>`, in file order. The round runs it from the project var `gate_files` before its first pass, with each name of `gate_steps` as `--steps` and the project var `gate_map` as `--map`. A `--steps` name of more than 64 characters is exit code 2, as the config refuses it in `gate_steps`.

#### The guard is the gate, not the label

The gate of a round runs only the commands of `gate_steps`, which the owner writes. No derived CI command runs. A gate step runs the code of the candidate head, so no read of the CI text can stop a network write by the gate. The build host of the gate holds no credential of the repository, so a publish that a CI step names cannot sign in there. The label below decides only which CI commands the round must account for.

The host still holds the cloud identity of the machine, which any gate step can reach. Issue #717 tracks it.

#### The label

The command labels each run step `step` or `refused`, and names a refused one in the output as `refused <name>: <reason>`. When the label cannot tell, it refuses. It never reads the step name, and it holds no list of tools. The command parses each file once and puts the node of each YAML alias in its place, so every check below reads a value given through an alias or a merge key where it is used. An alias inside the node it names makes the file not a workflow. A file whose tree, with each alias expanded, holds more than 100000 nodes is not a workflow either, and the error names the file and the bound. The command leaves out:

- A job that calls a reusable workflow.
- A job whose token of the run can write. The job `permissions` key wins over the file key. With no key at the job or the file, the token takes the default of the repository, which can write. Read only is `read-all`, `{}`, or a mapping of `read` and `none` values only. Any other value, an expression or a merge key included, can write.
- A job that names a secret or the token of the run anywhere in the job, any of its steps included, or in the file `env` or `defaults`. A later step can read what an earlier step writes to `GITHUB_ENV`, `GITHUB_OUTPUT` or a file, so a secret in one step leaves out the whole job. A secret is any text that names `secrets`. The token is an expression that reads `github.token`, or the `github` context as a whole: an index such as `github['token']`, the filter `github.*`, or a function of it such as `toJSON(github)` or `join(github.*, ',')`. A field such as `github.ref` is not the token. CI reads each `if` of a job or a step as an expression, with or without `${{ }}`, so the command reads the whole text of each `if` for a secret and for the token. A checkout action takes the token of the job, which the permissions rule above governs.
- A step that uses an action other than a checkout or a setup action (so a lint action is left out).
- A step whose shell is not exactly `bash` or `sh`. The shell comes from the step, then the job `defaults.run.shell`, then the file `defaults.run.shell`. A custom shell string such as `bash -e {0}` is refused.
- A step whose run text the shell reader of `check/shell` finds one of its kinds `git-write`, `opaque-command` or `unparsed` in. No other kind of the reader is judged.

Files that give no step are exit code 2.

#### The command of a step

The command of a derived step is its whole record: the run text, then each part of the context that CI runs it in, when set: `[shell <shell>]`, `[working-directory <folder>]`, `[env <names>]`, `[container <container>]`, `[continue-on-error <value>]` and `[if <condition>]`, the `if` of the step, which decides whether the step runs. The shell and the folder come from the step, then the job defaults, then the file defaults. The env names are the sorted names of the file, job and step `env`, with the names that a merge key merges, without values. The run text keeps each blank inside quotes as CI has it; outside quotes, a run of blanks is one space. The record holds no other part: a change to `runs-on`, `timeout-minutes`, the matrix, `services`, the `if` of the job or an env value leaves the key as it is.

#### The hold

`gate_map` maps each exact derived command, the whole record as the step line prints it, to a list of `gate_steps` names. A change in CI to the run text or to any part of the record stops the round. An empty list says that the command is not a check, such as an install. `--map` is one JSON object, given once. A command given twice, a null list, a blank command or name, and any other form are exit code 2. With `--steps` or `--map`, the command is exit code 2 with one line for each defect, and the round stops before its first pass:

- `unmapped <step name>: <command>`: a derived step whose command is no key. The match is exact: no trim, no substring.
- `stale <command>`: a key that no derived step has.
- `unknown-step <name>`: a name in the map that is not a gate step.

A `--map` with no `--steps` is exit code 2, and the message names `gate_steps`. The round refuses a project with `gate_files` and no `gate_steps` before it runs the command. A refused step needs no key, because it never runs. Add a refused step, such as the lint action, to `gate_steps` by hand.

