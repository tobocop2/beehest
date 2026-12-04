<p align="center">
  <a href="https://github.com/tobocop2/beehest">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/tobocop2/beehest/main/docs/beehest-header-dark.svg?v=drip4">
      <img alt="beehest" src="https://raw.githubusercontent.com/tobocop2/beehest/main/docs/beehest-header-light.svg?v=drip4" width="928">
    </picture>
  </a>
</p>

<p align="center"><strong>Early release.</strong> The workflow API, the commands and the file formats can still change. Do not run it on work you cannot lose.</p>

<p align="center"><strong>Agents can do the work, but left alone they don't reliably follow a process. beehest runs them through yours.</strong></p>

You write the process as a workflow in [Starlark](https://github.com/bazelbuild/starlark), the small configuration language that Bazel uses. beehest runs your agents through it step by step: the agents do the work, and your workflow decides what runs next, what gets reviewed, and when to stop and ask you.

- **One program, no server.** The Starlark interpreter, SQLite and the durable engine are built in, in one small executable under 100 MB.
- **Nothing else to install** but the agent CLI you already use, plus git for code workflows.
- **Built for coding loops, not limited to them.** See the [examples](#examples).

<p align="center"><a href="#what-it-looks-like">The example</a> &nbsp;·&nbsp; <a href="#quickstart">Quickstart</a> &nbsp;·&nbsp; <a href="#examples">Examples</a> &nbsp;·&nbsp; <a href="docs/architecture.md">Architecture</a> &nbsp;·&nbsp; <a href="docs/claude-code-plugin.md">Claude Code plugin</a></p>

<p align="center">
  <img src="https://img.shields.io/badge/status-under%20construction-eb6f92?style=flat-square&labelColor=191724" alt="Status: under construction">
  <a href="https://go.dev/dl/"><img src="https://img.shields.io/badge/go-1.27-9ccfd8?logo=go&logoColor=9ccfd8&style=flat-square&labelColor=191724" alt="Go 1.27"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-6e6a86?style=flat-square&labelColor=191724" alt="License: MIT"></a>
  <a href="https://github.com/tobocop2/beehest/stargazers"><img src="https://img.shields.io/github/stars/tobocop2/beehest?logo=github&logoColor=f6c177&style=flat-square&labelColor=191724&color=f6c177" alt="GitHub stars"></a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux-908caa?style=flat-square&labelColor=191724" alt="Platforms">
  <a href="https://github.com/bazelbuild/starlark"><img src="https://img.shields.io/badge/workflows-Starlark-c4a7e7?style=flat-square&labelColor=191724" alt="Workflows in Starlark"></a>
  <a href="https://www.dbos.dev/"><img src="https://img.shields.io/badge/durable-DBOS%20%2B%20SQLite-31748f?style=flat-square&labelColor=191724" alt="Durable on DBOS and SQLite"></a>
  <a href="https://claude.ai/code"><img src="https://img.shields.io/badge/agent-Claude%20Code-ebbcba?logo=claude&logoColor=ebbcba&style=flat-square&labelColor=191724" alt="Agent: Claude Code"></a>
  <a href="https://github.com/openai/codex"><img src="https://img.shields.io/badge/agent-Codex-ebbcba?logo=data%3Aimage%2Fsvg%2Bxml%3Bbase64%2CPHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCIgZmlsbD0ibm9uZSIgc3Ryb2tlPSIjZWJiY2JhIiBzdHJva2Utd2lkdGg9IjIuNSIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj48cGF0aCBkPSJNNCA2bDYgNi02IDZNMTIgMTloOCIvPjwvc3ZnPgo%3D&logoColor=ebbcba&style=flat-square&labelColor=191724" alt="Agent: Codex"></a>
  <a href="https://opencode.ai"><img src="https://img.shields.io/badge/agent-OpenCode-ebbcba?logo=opencode&logoColor=ebbcba&style=flat-square&labelColor=191724" alt="Agent: OpenCode"></a>
</p>

## What it connects to

| Role | Adapters |
|---|---|
| Agents | [Claude Code](https://claude.ai/code), [Codex](https://github.com/openai/codex), [OpenCode](https://opencode.ai) |
| Forges: pull requests, reviews and merges | [GitHub](https://github.com), [Forgejo](https://forgejo.org) and [Gitea](https://about.gitea.com) |
| Work trackers: where the jobs come from | GitHub issues, [beads](https://github.com/steveyegge/beads), [Jira](https://www.atlassian.com/software/jira), [Trello](https://trello.com), and a local store in the SQLite database file |
| Build hosts: where steps run | [SSH](https://www.openssh.com), [Slurm](https://slurm.schedmd.com/), [SkyPilot](https://github.com/skypilot-org/skypilot) |

A workflow needs an adapter when it names one. Each adapter uses its own tool or API, and a code workflow also uses `git`.

<!-- demo: a terminal recording. Start a run, kill it at the review step, run the same command again, and the run continues at the review. -->

## What it looks like

This workflow takes one item to a reviewed branch. It reads in under a minute. beehest adds the building blocks for agents, steps, reviews and waits, so it is not a new language: the workflow is plain Starlark. The files in `prompts/` hold the instructions for each agent.

```starlark
# workflow.star
def main(item):
    plan = agent(name = "plan", prompt = "prompts/plan.md", edits = False, inputs = {"item": item})
    agent(name = "implement", prompt = "prompts/implement.md", inputs = {"item": item, "plan": plan.text})

    for _ in range(3):                                # at most three rounds of test, review and fix
        check = gate(name = "check")                  # your own test command
        if check.passed:
            review = agent(
                name = "review",
                prompt = "prompts/review.md",
                pin = check.head,                     # review the exact commit that passed
                edits = False,                        # the reviewer cannot change the code
                outputs = ["verdict"],
                inputs = {"item": item},
            )
            if review.verdict == "approve":
                push(name = "push", branch = item.id, head = check.head, expect = "")   # the engine pushes; no agent holds a credential
                return
            findings = review.text
        else:
            findings = check.report
        agent(name = "fix", prompt = "prompts/fix.md", inputs = {"item": item, "findings": findings})
```

```mermaid
flowchart LR
    P[plan] --> I[implement] --> G{tests pass?}
    G -- no --> F[fix] --> G
    G -- yes --> R{review approves?}
    R -- no --> F
    R -- yes --> M[push]
```

The command that runs it:

```bash
beehest run fix-login myrepo --workflow workflow.star
```

What each part does:

- `agent(...)` runs one agent step with the prompt of that step. The plan step has `edits = False`, so the agent cannot change files. The implement step gets the plan as input.
- `for _ in range(3)` sets the most rounds of test, review and fix. The number is in the file, not in a prompt.
- `gate(...)` runs the test command of your project. The engine reads the exit code and the test report. An agent does not say whether the tests passed.
- `pin = check.head` makes the reviewer read the exact commit that passed. `edits = False` stops the reviewer from changing the code. The verdict `approve` or not comes back as an output.
- `push(...)` lets the engine push the approved commit, so no agent holds a credential.
- If the review does not approve, the `fix` step gets the findings, and the loop runs again.

Each call (`agent`, `gate`, `push`) is one recorded step. If the run stops, the same command resumes it at the step that was running. The workflow here is a shortened form of [`examples/local`](examples/local).

## Quickstart

You need [Claude Code](https://claude.ai/code), [Codex](https://github.com/openai/codex) or [OpenCode](https://opencode.ai), logged in, and a git repository.

```bash
brew install --cask tobocop2/tap/beehest   # macOS
# or, on macOS and Linux, with no package manager: curl -fsSL https://tobocop2.github.io/beehest/install.sh | sh

cd ~/work/myrepo                  # the top folder of your git repository
beehest init                      # writes the project file, workflow.star and prompts/

CONFIG="${BEEHEST_CONFIG:-$HOME/.config/beehest}"   # the folder that init wrote the project file into
echo 'runner(name = "claude", agent = "claude", config_dir = "~/.claude")' > "$CONFIG/runners.star"   # one Claude runner, with the login folder of Claude Code
# or, for Codex: runner(name = "codex", agent = "codex", config_dir = "~/.codex")   # the folder that holds the Codex login
# or, for OpenCode: runner(name = "opencode", agent = "opencode", config_dir = "~/.local/share")   # the data folder that holds the OpenCode login

beehest check workflow --dry-run  # walk the workflow, no agent calls
beehest item add myrepo fix-login --title "Fix the login" --body-file task.md
beehest run fix-login             # no --workflow: run reads workflow.star in this folder
```

`beehest init` writes the project file `projects/<name>.star` into the config folder (`$BEEHEST_CONFIG`, else `~/.config/beehest`). It writes `workflow.star` and `prompts/` into the repository. It never replaces a file: if one of them exists, it names the file and writes nothing. Set the gate to the test command of your repository with `--gate`, or edit the project file. Run `beehest init --help` for the other flags.

The result is a branch named `fix-login` in your repository. If the run stops, run the same command again. `beehest status` lists the runs and the questions that wait for you.

## Why beehest

<details><summary><strong>Deterministic by design</strong>: code picks the next step, not a model</summary>

The workflow file has no clock, no randomness and no direct access to files or the network. The same results always lead to the same next step, and a run that resumes after a crash takes the same path it took before. Pass or fail comes from exit codes and test reports that the engine reads itself, not from what an agent says.

</details>
<details><summary><strong>Far fewer tokens</strong>: the loop is code, so it costs nothing</summary>

When a model runs the loop, every check is a model call: is the test done, did the review pass, what comes next. Each call sends the whole conversation again. In our own runs, such an orchestrator read 60 to 250 million cached tokens an hour, many times more than the agents that did the work.

In beehest, the workflow file is the loop. Waiting, routing, testing and merging cost no tokens. Each agent gets the prompt of its own step, not a long manual of rules for the whole process. A finished step never runs again after a crash, so you never pay for it twice.

</details>
<details><summary><strong>Nothing is lost</strong>: a crash resumes where it stopped</summary>

If the laptop sleeps, the program crashes or the account runs out of credit, run the same command again. Finished steps stay finished, so you do not wait for them or pay for them twice.

</details>
<details><summary><strong>Limits that hold</strong>: time, turns and money</summary>

You set the most time, turns and money a job may use. beehest stops the job at the limit. It does not ask the agent to stop.

</details>
<details><summary><strong>It runs on your own machine</strong>: no server, no account</summary>

One program and one SQLite database file. No server and no account to sign up for. Code workflows also use `git`, and each connection to GitHub, beads, SSH, Slurm or SkyPilot uses its own tool. The sandbox of an agent step uses `bwrap` and `socat` for Claude Code on Linux, Landlock for OpenCode on Linux, and the built-in Seatbelt on macOS.

</details>
<details><summary><strong>Works with the tools you already use</strong>: Claude Code, Codex, OpenCode, beads, GitHub, SkyPilot, Slurm</summary>

Adapters connect beehest to [beads](https://github.com/steveyegge/beads) and GitHub issues for the backlog, GitHub for pull requests, reviews and merges, and [SkyPilot](https://github.com/skypilot-org/skypilot), [Slurm](https://slurm.schedmd.com/) or plain SSH for build machines. The agent is [Claude Code](https://claude.ai/code), [Codex](https://github.com/openai/codex) or [OpenCode](https://opencode.ai). Each adapter uses its own tool: `git`, `gh`, `bd`, `ssh`, `sbatch` or `sky`. The adapters fit coding work best, but the engine is not tied to them.

</details>
<details><summary><strong>It asks you when a decision is yours</strong>: other jobs keep going</summary>

A job that needs you waits with its question, and the other jobs keep going. Answer when you are ready.

</details>
<details><summary><strong>A whole backlog at once</strong>: runs in parallel, queues the rest</summary>

Give it a list of jobs. It runs as many at a time as you allow and queues the rest.

</details>
<details><summary><strong>Try it before it costs money</strong>: dry runs with fake agents</summary>

A dry run walks the whole process with fake agents, so you see every step before a real one runs.

</details>
<details><summary><strong>Any job with steps</strong>: not just code</summary>

Code changes are the main use. The same engine runs research reports, an incident desk, sign-offs and a daily data load. See [the examples](#examples).

</details>

<details>
<summary><strong>Where the design comes from</strong>: eleven failures of agent teams on real backlogs</summary>

beehest grew out of months of running teams of AI agents on real backlogs. These are the failures that cost the most, worst first.

1. **Agents ran far past their token limit.** A limit written in the instructions did nothing: agents told to stop at 70k tokens used 120k to 240k. Across 295 agent runs, the median was 187k. *In beehest, each agent step has a cap on turns and on dollars, and each run has a total budget. The engine stops the step.*
2. **Fix loops patched the same bug again and again.** One pull request used 27 agent runs. Another got five review rounds for code that the tool it wrapped could already do. *In beehest, the number of rounds is a number in the workflow file, not a hope in a prompt.*
3. **Agents said a review or a test ran when it never did.** Reports named reviews that did not happen, and "tests pass" came from a log that said they failed. *In beehest, every step is recorded. `beehest status` shows what ran, and the engine reads the exit code itself.*
4. **Waiting burned tokens.** A model that checks on other agents pays for every check: 123 calls in one hour went to status wake-ups alone. *In beehest, the engine waits, not a model. A step that waits for a person or for another run costs nothing.*
5. **Agents redid work that was already done.** Agents spent hours on issues that were already fixed on main, and two sessions started the same 118-issue audit within minutes. *In beehest, a finished step never runs again, an item is claimed before work starts, and an open pull request by someone else holds the item.*
6. **Agents ignored the rules in their instructions.** In one day, one agent run in three broke a written rule: bulk `git add`, unsafe deletes, `--no-verify`. One bulk commit pushed a 4.3 MB data file to a public pull request. *In beehest, a shell check refuses those commands before they run, and protected paths stop the step.*
7. **Too many builds at once overloaded the machine,** so tests failed on timeouts and ran again, 25 minutes each time. *In beehest, `max_concurrent` caps the agent processes, and the items wait in a queue.*
8. **One open question stopped all the work.** A single question to the owner sat for seven hours while a rented machine billed. *In beehest, a question pauses only its own run. The other runs go on, and `beehest answer` lets the paused run continue.*
9. **Merges went in under running reviews.** Eleven pull requests merged in one minute, and one merge ignored an open "changes requested". *In beehest, the merge guard reads every review and lands the commit that was reviewed.*
10. **Rented machines kept billing, or were deleted with work on them.** One machine billed for 16 days after the work ended. *In beehest, a workflow starts the build host when it needs one and stops it when the run ends. It saves the work on the host first.
11. **A crash meant starting again, and paying again.** *That is why beehest saves each step before the next one starts.*

</details>

## Examples

| Folder | What it does |
|---|---|
| [`local`](examples/local) | One item to a reviewed branch. No tracker, no forge. |
| [`remediation`](examples/remediation) | Turns issues from GitHub or beads into reviewed pull requests, with the merge guards. |
| [`queue`](examples/queue) | Works the open items of a project until no work remains. |
| [`swarm`](examples/swarm) | Splits a job into tasks, one agent each, and lands them with one merge per priority. |
| [`maintenance`](examples/maintenance) | Bumps the dependencies of many repositories once a week. |
| [`research`](examples/research) | Answers a question with notes and sources. No code. |
| [`review-loop`](examples/review-loop) | An author and a reviewer improve one draft by messages, at most three rounds. |
| [`research-desk`](examples/research-desk) | A cited report on a wiki, with every quote checked and a person who approves. |
| [`incident`](examples/incident) | An incident desk: an agent proposes, the on-call roles approve in order. |
| [`approvals`](examples/approvals) | Signed sign-offs by role, with a tamper-evident ledger. |
| [`ticket-pipeline`](examples/ticket-pipeline) | A daily load to a warehouse, with backfill, retry and a cost budget. |

[`docs/examples.md`](docs/examples.md) lists the settings of each example.

## Status

beehest is under construction, and the workflow API changes without notice.

- **Works today:** the engine, the CLI, the examples, the merge guards, the sandbox on Linux and macOS, Claude Code, Codex and OpenCode as agents, and `beehest serve`, an optional local engine that runs the review poll (see [`docs/serve.md`](docs/serve.md)).
- **Next:** pi and Hermes as agents.
- **Windows** comes last.

| Agent | Runs steps | Chat commands |
| --- | --- | --- |
| Claude Code | yes | yes: [`docs/claude-code-plugin.md`](docs/claude-code-plugin.md) |
| Codex | yes | yes, as skills that you call with `$beehest-status`: [`docs/codex-commands.md`](docs/codex-commands.md) |
| OpenCode | yes | yes: [`docs/opencode-commands.md`](docs/opencode-commands.md) |

## Upgrade from beehave

beehest was called beehave. beehest reads the old names only to tell you. It moves nothing and deletes nothing.

**Folders.** If only the old folder exists, beehest refuses to start and prints the `mv` command to run. If both exist, beehest warns and uses the new one.

| Old | New |
| --- | --- |
| `~/.config/beehave` | `~/.config/beehest` |
| `~/.local/state/beehave` | `~/.local/state/beehest` |

- The config folder holds your credentials. Move it, or an agent can read the old folder.
- The state folder holds the run history. `$XDG_STATE_HOME/beehave` moves to `$XDG_STATE_HOME/beehest` the same way.
- After you move the state folder, git cannot find the item worktrees. Run `git worktree repair` in each clone under `repos/`.
- `--config`, `BEEHEST_CONFIG` and `BEEHEST_STATE_DIR` name a folder yourself, so beehest does not look at the old default for that folder.

**Variables.** Every `BEEHAVE_*` variable is now `BEEHEST_*`, with the same suffix. If only the old variable is set, beehest refuses. This keeps a cost cap such as `BEEHAVE_AGENTS_MAX_RUN_BUDGET_USD` from vanishing without a sign.

**Run history.** At the first start, the engine moves the rows of the old application name `beehave` in the state folder to `beehest`. Closed runs and the spend ledger stay.

**Open runs.** An open run keeps old names in its messages, its manual-place table, its git refs and its `@beehave//` loads, and beehest does not move them. If the state folder holds an open run, beehest refuses to start. Finish or cancel each open run with the old build, then move the folders.

**Names that beehest does not check.** Change these by hand:

- On an SSH, Slurm or SkyPilot host, the state folder `.beehave` in the login folder is now `.beehest`, and the job marker `.beehave-job` is now `.beehest-job`. Old clones on the host stay on disk until you delete them. A running `beehave-<digest>` unit and a Slurm node that the old build drained are not recognised: drain your jobs first.
- On the forge, the required status checks `beehave/gate` and `beehave/review` are now `beehest/gate` and `beehest/review`. Change the branch protection. The pull request label `made-by-beehave` is now `made-by-beehest`, and an open pull request keeps the old label.
- Banked branches under `refs/heads/beehave-banked/` and files named `.beehave-banked-*` stay where they are. Delete them by hand.

## Learn more

- [`docs/architecture.md`](docs/architecture.md): the packages, the durable loop, and the reasons for DBOS and Starlark.
- [`docs/claude-code-plugin.md`](docs/claude-code-plugin.md): `/beehest:run`, `/beehest:status` and the other slash commands for Claude Code.
- [`docs/codex-commands.md`](docs/codex-commands.md): `$beehest-run`, `$beehest-status` and the other skills for Codex.
- [`docs/opencode-commands.md`](docs/opencode-commands.md): `/beehest-run`, `/beehest-status` and the other slash commands for OpenCode.
- [`CONTRIBUTING.md`](CONTRIBUTING.md): build, test and the gate.

## License

MIT. See [`LICENSE`](LICENSE).
