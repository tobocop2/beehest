<p align="center">
  <a href="https://github.com/tobocop2/beehest">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/tobocop2/beehest/main/docs/beehest-header-dark.svg?v=drip4">
      <img alt="beehest" src="https://raw.githubusercontent.com/tobocop2/beehest/main/docs/beehest-header-light.svg?v=drip4" width="928">
    </picture>
  </a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/status-under%20construction-eb6f92?style=flat-square&labelColor=191724" alt="Status: under construction">
  <a href="https://go.dev/dl/"><img src="https://img.shields.io/badge/go-1.27-9ccfd8?logo=go&logoColor=9ccfd8&style=flat-square&labelColor=191724" alt="Go 1.27"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-6e6a86?style=flat-square&labelColor=191724" alt="License: MIT"></a>
  <a href="https://github.com/tobocop2/beehest/stargazers"><img src="https://img.shields.io/github/stars/tobocop2/beehest?logo=github&logoColor=f6c177&style=flat-square&labelColor=191724&color=f6c177" alt="GitHub stars"></a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux-908caa?style=flat-square&labelColor=191724" alt="Platforms">
  <a href="https://github.com/bazelbuild/starlark"><img src="https://img.shields.io/badge/workflows-Starlark-c4a7e7?style=flat-square&labelColor=191724" alt="Workflows in Starlark"></a>
  <a href="https://www.dbos.dev/"><img src="https://img.shields.io/badge/durable-DBOS%20%2B%20SQLite%20%7C%20Postgres-31748f?style=flat-square&labelColor=191724" alt="Durable on DBOS, with SQLite or Postgres"></a>
  <a href="https://claude.ai/code"><img src="https://img.shields.io/badge/agent-Claude%20Code-ebbcba?logo=claude&logoColor=ebbcba&style=flat-square&labelColor=191724" alt="Agent: Claude Code"></a>
  <a href="https://github.com/openai/codex"><img src="https://img.shields.io/badge/agent-Codex-ebbcba?logo=data%3Aimage%2Fsvg%2Bxml%3Bbase64%2CPHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCIgZmlsbD0ibm9uZSIgc3Ryb2tlPSIjZWJiY2JhIiBzdHJva2Utd2lkdGg9IjIuNSIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj48cGF0aCBkPSJNNCA2bDYgNi02IDZNMTIgMTloOCIvPjwvc3ZnPgo%3D&logoColor=ebbcba&style=flat-square&labelColor=191724" alt="Agent: Codex"></a>
  <a href="https://opencode.ai"><img src="https://img.shields.io/badge/agent-OpenCode-ebbcba?logo=opencode&logoColor=ebbcba&style=flat-square&labelColor=191724" alt="Agent: OpenCode"></a>
</p>

<p align="center"><strong>beehest is a workflow engine for coding agents.</strong></p>

<p align="center"><strong>Agents can do the work, but left alone they don't reliably follow a process. beehest runs them through yours.</strong></p>

<p align="center"><strong>Early release.</strong> The workflow API, the commands and the file formats can still change. Do not run it on work you cannot lose.</p>

## What beehest is

An AI coding agent, such as Claude Code or Codex, is good at one task. Give it a long job with many steps, and it can skip a review, forget a rule or stop in the middle. You then watch it, or you start it again.

beehest is a command-line program that fixes this. You write the process as a short workflow file: plan, build, test, review, fix, push. beehest runs your agents through that file, one step at a time. The agents do the work. The workflow decides what runs next, what gets reviewed, and when to stop and ask you.

It replaces the central agent that a team keeps running to steer the other agents. That agent costs tokens and forgets the rules. In beehest, a plain file holds the process.

It is for developers who use coding agents and want the same process on every job. You write the workflow in [Starlark](https://github.com/bazelbuild/starlark), the small configuration language that Bazel uses.

## Why beehest

**Your agents don't get to decide they're done.** beehest runs your tests, reads the result and pushes the commit itself.

- **Use the agents you have.** Claude Code, Codex, Gemini CLI or OpenCode, with the login you already use (Codex and Gemini are new, see [status](#status)).
- **One program on your own machine.** No server to run, no account, and beehest sends no telemetry. The state is in SQLite files, or in your Postgres. Nothing else to install but your agent CLI, plus git for code work. See [one program](docs/getting-started.md#one-program).
- **A crash does not cost you finished steps.** Run the same command, and the run goes on at the step that stopped.
- **Your process is real code.** Loops, functions and shared files in [Starlark](https://github.com/bazelbuild/starlark), not a prompt. A workflow file has no clock, no randomness and no I/O, so it acts only through recorded steps.

| If you know | It is good at | What beehest adds |
|---|---|---|
| [Claude Code workflows](https://code.claude.com/docs/en/workflows) | Running many subagents from one script | A run that you take up again after you quit, with the same command. Four agent CLIs. Tests that the engine runs itself |
| [Claude Squad](https://github.com/smtg-ai/claude-squad), [Conductor](https://www.conductor.build/docs/) | Running several agents side by side, each in its own workspace | The process: the order of the steps, the tests, the review and the push |
| [Temporal](https://docs.temporal.io/temporal), [DBOS](https://docs.dbos.dev/golang/tutorials/workflow-tutorial), [Restate](https://docs.restate.dev/) | Durable runs that survive crashes | Agent, test, review and merge steps, ready to call. beehest is built on DBOS |
| Agent frameworks, such as [CrewAI](https://docs.crewai.com/introduction) | Building your own agents and agent workflows | Your coding agents at work as they are, with your tests to decide. You build no agent |
| [Archon](https://github.com/coleam00/Archon), the closest tool | Running coding agents through YAML workflows, the same way every time | The workflow as code in Starlark. A [review and fix loop](docs/design/workflow-files.md#loading-files-and-pinning) in the binary, which gives the late fix rounds to a fresh agent, on a stronger model if you name one |

For one quick task, your agent is enough. For work that needs a process, use beehest.

## Contents

- [Why beehest](#why-beehest): what it adds to the tools you know.
- [What it looks like](#what-it-looks-like): one short workflow, step by step.
- [The building blocks](#the-building-blocks): the steps that a workflow calls.
- [Quickstart](#quickstart): install and run it.
- [What beehest takes off your agent](#what-beehest-takes-off-your-agent): for developers who already run agent loops.
- [What it connects to](#what-it-connects-to): agents, forges, work trackers and build hosts.
- [Examples](#examples): eleven workflows to copy.
- [Status](#status) and [Learn more](#learn-more).


## What it looks like

This workflow takes one item to a reviewed branch. It reads in under a minute. beehest adds the building blocks for agents, steps, reviews and waits. The workflow is plain Starlark, not a new language. The files in `prompts/` hold the instructions for each agent.

```starlark
# workflow.star
def main(item):
    plan = agent(name = "plan", prompt = "prompts/plan.md", model = "opus", edits = False, inputs = {"item": item})
    agent(name = "implement", prompt = "prompts/implement.md", model = "opus", inputs = {"item": item, "plan": plan.text})
    since = "origin/" + facts().base_branch           # each review reads every commit of the item

    for _ in range(3):                                # at most three rounds of test, review and fix
        check = gate(name = "check")                  # your own test command
        if check.passed:
            review = agent(
                name = "review",
                prompt = "prompts/review.md",
                model = "opus",
                pin = check.head,                     # review the exact commit that passed
                edits = False,                        # the reviewer has no edit tools
                outputs = ["verdict"],
                inputs = {"item": item, "since": since, "head": check.head},
            )
            if review.verdict == "approve":
                push(name = "push", branch = item.id, head = check.head, expect = "")   # the engine pushes; no agent holds a credential
                return
            findings = review.text
        else:
            findings = check.report
        agent(name = "fix", prompt = "prompts/fix.md", model = "opus", inputs = {"item": item, "findings": findings})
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

- `agent(...)` runs one agent step with the prompt of that step. The plan step has `edits = False`, which removes the edit tools of the agent. It does not stop a shell command that writes a file. The implement step gets the plan as input.
- `for _ in range(3)` sets the most rounds of test, review and fix. The number is in the file, not in a prompt.
- `gate(...)` runs the test command of your project. The engine reads the exit code and the test report. An agent does not say whether the tests passed.
- `pin = check.head` makes the reviewer read the exact commit that passed. `edits = False` removes the edit tools of the reviewer. The verdict `approve` or not comes back as an output.
- `since` and `head` name the range that `prompts/review.md` tells the reviewer to read. A review after a fix reads the whole change again, not only the fix.
- `push(...)` lets the engine push the approved commit, so no agent holds a credential.
- If the review does not approve, the `fix` step gets the findings, and the loop runs again.

Each call (`agent`, `gate`, `push`) is one recorded step. If the run stops, the same command resumes it at the step that was running. This workflow is a shortened form of [`examples/local`](examples/local).

## The building blocks

A workflow is made of steps such as `agent`, `gate`, `wait` and `merge`. beehest saves each step when it ends. After a crash, a finished step does not run again. A step that was running when the run stopped can run again, and [a few are not safe to repeat today](docs/design/workflow-files.md#a-step-that-ran-when-the-engine-stopped).

<!-- blocks:begin, written by make docs-blocks -->
<details>
<summary>All 71 building blocks</summary>

For the arguments and the results, see [building blocks](docs/building-blocks.md). For workflows that use them, see the [examples](examples). The Needs column says what a project must have for the block. An empty cell means neither a repository nor a forge.

**Do work**

| Block | What it does | Needs |
|---|---|---|
| `agent` | Run one agent step and return what the agent wrote. |  |
| `command` | Run a program as a recorded step and return its stdout, stderr and rc. |  |
| `gate` | Run your tests, or a program that you name, and report if they pass. | a repository, unless `run` is given |
| `write` | Change a system outside the run, with a read-back and an undo. |  |
| `sandbox` | Make a sandbox for a command step. |  |
| `host_up` | Start the build host of the project, if it is not up. |  |
| `host_teardown` | Stop the build host that this chain of runs started. |  |

**Wait and talk**

| Block | What it does | Needs |
|---|---|---|
| `wait` | Ask the owner a question and return the answer, or timed_out true at the deadline. |  |
| `sleep` | Pause the run for a set time. |  |
| `send` | Send a message to a parent run, a child run or an item. |  |
| `recv` | Wait for the next message of a topic. |  |
| `publish` | Set a value that the parent run can read. |  |
| `progress` | Read the values that the child runs published. |  |
| `stream` | Read the agent stream of a child run. |  |

**Run many**

| Block | What it does | Needs |
|---|---|---|
| `spawn` | Start items as runs of the same workflow. |  |
| `gather` | Wait for child runs and return their results. |  |
| `first_of` | Wait for the first ended run, message or timeout. |  |
| `cancel` | End one child run and its children. |  |
| `run_read` | Return the last run of each item, and the free slots. |  |
| `lease_take` | Hold a named lease of the project across steps. |  |
| `lease_release` | Free a lease that this run holds. |  |

**Deliver**

| Block | What it does | Needs |
|---|---|---|
| `push` | Push a commit to a branch. The engine does it, not the agent. | a repository |
| `pr_open` | Open the draft pull request of the item. | a forge |
| `pr_review` | Post a review on a pull request, at the commit that you read. | a forge |
| `merge` | Merge a group of pull requests in order. | a forge |
| `pr_checks` | Read the checks of the head of a pull request. | a forge |
| `pr_feedback` | Read the reviews and review threads of a pull request. | a forge |
| `pr_thread_resolve` | Resolve one review thread. | a forge |
| `pr_comment` | Comment on a pull request. | a forge |
| `pr_edit` | Replace the title or the body of the pull request of the item. | a forge |
| `pr_read` | Read the pull request of an item. | a forge |
| `pr_state` | Read if a pull request is open, closed or merged. | a forge |
| `pr_fetch` | Fetch the head of a pull request. | a forge |
| `pr_list` | List the open pull requests. |  |
| `pr_merged` | List the pull requests that were merged into a base. |  |
| `pr_history` | List every pull request of an item. | a repository |
| `remote_branch` | Read if the remote holds the branch of an item. | a repository |
| `pr_closing` | Return the issues that a merge would close. | a repository |
| `pr_take` | Post a notice on another person's pull request, or take it over. | a forge |
| `preflight` | Check that the pull request of the item can go on. | a forge |
| `ci_sweep` | Cancel or rerun Actions runs, if the project sets vars.ci_once. | a repository |
| `push_tag` | Push a tag. The push never moves a tag. | a repository |
| `hand_off` | Mark pull requests ready and wait until each is merged or set aside. | a forge |
| `landing_proof` | Check that each merged pull request is on the base. | a forge |
| `base_tip` | Fetch the base branch and return its newest commit. | a forge |

**Items and issues**

| Block | What it does | Needs |
|---|---|---|
| `item_read` | Read the item of the run, or its parent. |  |
| `item_list` | List the open items of the project. |  |
| `item_create` | File a new item in the tracker. |  |
| `item_comment` | Comment on an item. |  |
| `item_status` | Set an item to open, closed or hold. |  |
| `item_stop` | Record why an item stopped. |  |
| `issue_state` | Read if an issue is open or closed. | a repository |
| `issue_edit` | Change the labels or the milestone of an issue or pull request. | a forge |
| `issue_assignees` | Return who holds an issue. | a forge |
| `keep_issues` | Find the issues that a line says to keep open. |  |
| `closing_references` | Find the issues that a text closes. |  |

**Rounds**

| Block | What it does | Needs |
|---|---|---|
| `round_pass` | Read the current pass of a round and its open runs. |  |
| `next_pass` | Queue the next pass of the round. |  |
| `round_cut` | Cut the next round branch. | a forge |
| `round_sync` | Merge the trunk into the round branch through a pull request. | a forge |
| `round_land` | Merge that sync pull request. | a forge |
| `integration_pull` | Find or open the integration pull request of a round. | a forge |

**Read the run and match text**

| Block | What it does | Needs |
|---|---|---|
| `facts` | Return the facts of the project. |  |
| `env` | Read an environment variable of the engine. |  |
| `now` | Return the time in UTC. |  |
| `earlier_calls` | Count the calls of a step in earlier runs of the item. |  |
| `earlier_reads` | Return the results of earlier steps. |  |
| `patched` | Let a changed workflow keep the old path for open runs. |  |
| `struct` | Make a struct from any keywords. |  |
| `paths_outside` | Return the paths that no allowed pattern matches. |  |
| `forbidden_patterns` | Find which forbidden patterns a text matches. |  |

</details>
<!-- blocks:end -->

## Quickstart

You need [Claude Code](https://claude.ai/code), [Codex](https://github.com/openai/codex), the [Gemini CLI](https://github.com/google-gemini/gemini-cli) or [OpenCode](https://opencode.ai), logged in, and a git repository. Codex and Gemini are new, see [status](#status).

```bash
brew install --cask tobocop2/tap/beehest   # macOS
# or, on macOS and Linux: curl -fsSL https://tobocop2.github.io/beehest/install.sh | sh
# on Arch Linux, use the line above: the AUR package beehest-bin comes with the first stable release
# or, with Go 1.27 or later, for releases after 0.1.0-alpha.13: go install github.com/tobocop2/beehest/cmd/beehest@latest
# or, with Docker or Nix: see docs/getting-started.md

cd ~/work/myrepo                  # the top folder of your git repository
beehest init --agent claude       # writes runners.star, the project file, workflow.star and prompts/
beehest doctor                    # checks the tools and the login

beehest check workflow --dry-run  # walk the workflow, no agent calls
beehest item add myrepo fix-login --title "Fix the login" --body-file task.md
beehest run fix-login             # no --workflow: run reads workflow.star in this folder
```

The result is a branch named `fix-login` in your repository. If the run is interrupted, run the same command again. If it fails, run `beehest resume fix-login` and then `beehest run fix-login`: the run goes on from its last finished step. To start a new run instead, run `beehest cancel fix-login` and then `beehest run fix-login`. `beehest status` lists the runs and the questions that wait for you.

With Codex, Gemini or OpenCode, name a model: `beehest init --agent codex --model <name>`. To see the names, type `/model` in Codex or Gemini, or run `opencode models`.

`beehest init` sets no dollar cap. To limit what a run spends, set `agents(max_run_budget_usd = 5)` in `runners.star`: a run that has spent that much starts no new step. With Claude Code or OpenCode, set `max_budget_usd` too: it caps one step, and it lets the run cap count a step that a crash ended. Do not set it with Codex or Gemini, because the step then does not start. With these two, the run cap also needs the price of your model in a [`price(...)`](docs/design/configuration.md#price) line. A [round](docs/design/durable-loop.md#a-round-needs-a-cap) does not start until you set `max_week_budget_usd`. With a local model or a subscription, you can set `allow_uncapped_rounds = True` instead.

[Getting started](docs/getting-started.md) explains what `beehest init` writes, the runner for each agent, and the `repo` setting that a project with a GitHub, Forgejo or Gitea forge needs.

## What beehest takes off your agent

Many setups use one central agent to run the whole process from a prompt. That agent picks each step, drives the other agents and learns each tool. Its context grows, and it drifts from the rules. In beehest, the workflow makes each decision, and small adapters run the tools. Your tokens go to the work.

[Why beehest](docs/why-beehest.md#what-beehest-takes-off-your-agent) has the full table that compares a central agent with beehest, job by job. The same page covers the token cost, the resume after a crash, the limits that hold, and the eleven failures that shaped the design.

## What it connects to

| Role | Adapters |
|---|---|
| Agents | [Claude Code](https://claude.ai/code), [Codex](https://github.com/openai/codex), [Gemini CLI](https://github.com/google-gemini/gemini-cli), [OpenCode](https://opencode.ai) |
| Forges: pull requests, reviews and merges | [GitHub](https://github.com), [Forgejo](https://forgejo.org) and [Gitea](https://about.gitea.com) |
| Work trackers: where the jobs come from | GitHub issues, [beads](https://github.com/steveyegge/beads), [Jira](https://www.atlassian.com/software/jira), [Trello](https://trello.com), and a local store in the SQLite files of the state folder, or in Postgres |
| Build hosts: where steps run | [SSH](https://www.openssh.com), [Slurm](https://slurm.schedmd.com/), [SkyPilot](https://github.com/skypilot-org/skypilot) |

A workflow needs an adapter when it names one. Each adapter uses its own tool or API, and a code workflow also uses `git`.

## Examples

| Folder | What it does |
|---|---|
| [`local`](examples/local) | One item to a reviewed branch. No tracker, no forge. |
| [`remediation`](examples/remediation) | Turns issues from GitHub or beads into reviewed pull requests, with the merge guards. |
| [`selfdrive`](examples/selfdrive) | Runs the remediation workflow on the issues of beehest itself. A tmux view of the runs is optional. |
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

- **Works today:** the engine, the CLI, the examples, the merge guards, the sandbox on Linux and macOS, Claude Code and OpenCode as agents, and `beehest serve`, an optional local engine that runs the review poll (see [`docs/serve.md`](docs/serve.md)).
- **New:** Codex and Gemini. The adapters are built and tested, but no run with a hosted model has proved them yet.
- **Next:** pi and Hermes as agents.
- **Windows** comes last.

| Agent | Runs steps | Chat commands |
| --- | --- | --- |
| Claude Code | yes | yes: [`docs/claude-code-plugin.md`](docs/claude-code-plugin.md) |
| Codex | new | yes, as skills that you call with `$beehest-status`: [`docs/codex-commands.md`](docs/codex-commands.md) |
| Gemini | new | not yet |
| OpenCode | yes | yes: [`docs/opencode-commands.md`](docs/opencode-commands.md) |

## Learn more

- [`docs/getting-started.md`](docs/getting-started.md): install options, what `beehest init` writes, and the runner for each agent.
- [`docs/why-beehest.md`](docs/why-beehest.md): the comparison with a central agent, the token cost, and the failures behind the design.
- [`docs/architecture.md`](docs/architecture.md): the packages, the durable loop, and the reasons for DBOS and Starlark.
- [`docs/claude-code-plugin.md`](docs/claude-code-plugin.md): `/beehest:run`, `/beehest:status` and the other slash commands for Claude Code.
- [`docs/codex-commands.md`](docs/codex-commands.md): `$beehest-run`, `$beehest-status` and the other skills for Codex.
- [`docs/opencode-commands.md`](docs/opencode-commands.md): `/beehest-run`, `/beehest-status` and the other slash commands for OpenCode.
- [`CONTRIBUTING.md`](CONTRIBUTING.md): build, test and the gate.

## License

MIT. See [`LICENSE`](LICENSE). The licences of the libraries in the program are in [`THIRD_PARTY_NOTICES`](THIRD_PARTY_NOTICES).
