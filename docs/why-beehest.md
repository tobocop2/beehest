# Why beehest

beehest is a workflow engine for coding agents.

This page is for developers who already run agent loops. It compares a central agent that runs the process with beehest, then lists the properties that follow and the failures that shaped the design. For a first look, start with the [README](../README.md).

## What beehest takes off your agent

Your agents do the work. beehest controls the process and runs the tools around the work, so your tokens go to the work.

In many setups, one central agent runs the whole process from a prompt. It picks the next step, drives the other agents, and learns each tool as it goes. This costs tokens. Its context grows until it drifts from the rules, and it needs a strong model to do the job well. In beehest, the workflow makes each decision, and the adapters run the tools. An adapter is a small part that runs one tool for the workflow.

| The job | A central agent | beehest |
|---|---|---|
| Next step, review loop, when to stop | Decides each time, from the prompt. | The workflow decides. The review rounds, the gate and the approval check are code. See [the workflow API](design/workflow-api.md) and [the gate](design/gate.md). |
| The other agents | Starts, watches and messages each one. | Each `agent` call is one step, with its own prompt and a cap on its turns. Agents that report cost also get a cap on dollars. See [agent runs](design/agent-runs.md) and [configuration](design/configuration.md). |
| Pull requests, reviews and merges | Learns the forge's tools and their edge cases. | The forge adapter opens the pull request and reads the reviews. The merge guards refuse an unsafe merge. See [merge](design/merge.md) and [forge](design/forge.md). |
| Work tracker | Learns the work tracker and claims items by hand. | The work tracker adapter reads the items and claims each one before work starts. See [tracker and forge](design/tracker-and-forge.md). |
| Build hosts | Learns each host tool, and must remember to stop the machine. | The host adapter brings the host up, runs the job and saves its work. A host that the provider creates deletes itself when idle. See [build hosts](design/hosts.md). |
| The process state | Keeps it in one growing context, which needs compaction and drifts from the rules. | The engine keeps it in its store. Each `agent` call starts a new session. The engine resumes a session when the workflow sets `resume`, and after a lost run or a limit. See [the durable loop](design/durable-loop.md) and [agent runs](design/agent-runs.md). |
| The model | One model must direct, use the tools and follow the process. | Each step can name its own model. A small task can use a small model. See [the workflow API](design/workflow-api.md). |
| A crash | Loses its place. | The run resumes at the last finished step. See [the durable loop](design/durable-loop.md). |
| Tokens | Pays for every check and every wait. | The engine routes, waits, tests and merges with no model call. Only the agent steps cost tokens. |
| The same input twice | Can take a different path. | The same results lead to the same step. Starlark has no clock, no randomness and no I/O. See [why Starlark](design/why-dbos-and-starlark.md). |

Each agent reads its prompt, does its task and reports back.

## Deterministic by design

Code picks the next step, not a model. The workflow file has no clock, no randomness and no direct access to files or the network. A run that resumes after a crash takes the same path it took before. Pass or fail comes from test reports that the engine reads itself.

## Far fewer tokens

The loop is code, so it costs nothing. When a model runs the loop, every check is a model call: is the test done, did the review pass, what comes next. Each call sends the whole conversation again. In our own runs, such an orchestrator read 60 to 250 million cached tokens an hour, many times more than the agents that did the work.

In beehest, the workflow file is the loop. Waiting, routing, testing and merging make no model call. Each agent gets the prompt of its own step, not a long manual of rules for the whole process. A finished step never runs again after a crash, so you never pay for it twice.

## Nothing is lost

A crash resumes where it stopped. If the laptop sleeps, the program crashes or the account runs out of credit, run the same command again. Finished steps stay finished, so you do not wait for them or pay for them twice.

## Limits that hold

You set the most time, turns and money a job may use. beehest stops the job at the limit. It does not ask the agent to stop.

## It runs on your own machine

There is no server and no account. beehest is one program and the SQLite files of the state folder. To keep the state in a Postgres database that you run, set `BEEHEST_DATABASE_URL`. Code workflows also use `git`, and each connection to GitHub, beads, SSH, Slurm or SkyPilot uses its own tool. The sandbox of an agent step uses `bwrap` and `socat` for Claude Code on Linux, Landlock for OpenCode on Linux, and the built-in Seatbelt on macOS.

## It asks you when a decision is yours

A job that needs you waits with its question, and the other jobs keep going. Answer when you are ready.

## A whole backlog at once

Give beehest a list of jobs. It runs as many at a time as you allow and queues the rest.

## Try it before it costs money

A dry run walks the whole process with fake agents, so you see every step before a real one runs.

## Any job with steps

Code changes are the main use. The same engine runs research reports, an incident desk, sign-offs and a daily data load. See [the examples](../README.md#examples).

## Where the design comes from

beehest grew out of months of running teams of AI agents on real backlogs. These are the eleven failures that cost the most, worst first.

1. **Agents ran far past their token limit.** A limit written in the instructions did nothing: agents told to stop at 70k tokens used 120k to 240k. Across 295 agent runs, the median was 187k. *In beehest, each agent step has a cap on turns and on dollars, and each run has a total budget. The engine stops the step.*
2. **Fix loops patched the same bug again and again.** One pull request used 27 agent runs. Another got five review rounds for code that the tool it wrapped could already do. *In beehest, the number of rounds is a number in the workflow file, not a hope in a prompt.*
3. **Agents said a review or a test ran when it never did.** Reports named reviews that did not happen, and "tests pass" came from a log that said they failed. *In beehest, every step is recorded. `beehest status` shows what ran, and the engine reads the exit code itself.*
4. **Waiting burned tokens.** A model that checks on other agents pays for every check: 123 calls in one hour went to status wake-ups alone. *In beehest, the engine waits, not a model. A step that waits for a person or for another run costs nothing.*
5. **Agents redid work that was already done.** Agents spent hours on issues that were already fixed on main, and two sessions started the same 118-issue audit within minutes. *In beehest, a finished step never runs again, an item is claimed before work starts, and an open pull request by someone else holds the item.*
6. **Agents ignored the rules in their instructions.** In one day, one agent run in three broke a written rule: bulk `git add`, unsafe deletes, `--no-verify`. One bulk commit pushed a 4.3 MB data file to a public pull request. *In beehest, a shell check refuses those commands before they run, and protected paths stop the step.*
7. **Too many builds at once overloaded the machine,** so tests failed on timeouts and ran again, 25 minutes each time. *In beehest, `max_concurrent` caps the agent processes, and the items wait in a queue.*
8. **One open question stopped all the work.** A single question to the owner sat for seven hours while a rented machine billed. *In beehest, a question pauses only its own run. The other runs go on, and `beehest answer` lets the paused run continue.*
9. **Merges went in under running reviews.** Eleven pull requests merged in one minute, and one merge ignored an open "changes requested". *In beehest, the merge guard reads every review and lands the commit that was reviewed.*
10. **Rented machines kept billing, or were deleted with work on them.** One machine billed for 16 days after the work ended. *In beehest, a workflow starts the build host when it needs one and stops it when the run ends. It saves the work on the host first.*
11. **A crash meant starting again, and paying again.** *That is why beehest saves each step before the next one starts.*
