# Agent logins that beehest can use. One login for one run: beehest never
# switches login inside one lane.
# No token or real account name belongs in this file.
# beehest sets CLAUDE_CONFIG_DIR to the config_dir of the chosen runner in the run environment.
# The Claude CLI then uses the login stored for that folder. Log in once with:
#   CLAUDE_CONFIG_DIR=<config_dir> claude
# This file calls four constructors: pool(), agents(), runner() and price(). Each takes keyword arguments only.
# Arguments of runner(): name (once each), agent (claude, codex, gemini or opencode), config_dir, keychain.
# keychain is optional. It names the macOS Keychain entry that holds a login token, for a machine
# with no logged-in profile. Make the token with `CLAUDE_CONFIG_DIR=<config_dir> claude setup-token`
# and store it with:
#   security add-generic-password -s <keychain> -a $USER -w

# pool() sets the usage caps, in percent. Each argument names a usage window that an agent reports.
# Claude reports five_hour and seven_day. `beehest run` picks the Claude runner that is under
# both caps, with the lowest seven-day use, then the lowest five-hour use. A runner whose usage
# cannot be read, or that is not logged in, is never picked; `beehest doctor` names it. When no runner is under both caps, the run stops
# with exit 3 and names the earliest reset time. Both arguments are optional. Call pool() once.
pool(
    five_hour = 90,
    seven_day = 95,
)
# usage_window() declares a usage window that beehest counts itself, for an agent that reports no usage (opencode, for example).
# The window is a cell of a fixed grid that starts at the anchor and repeats every `hours`; budget is the amount that is 100 percent, in unit (usd or calls).
# max is the default cap in percent, and pool(<name> = N) sets it. A step with a `fallback` runs on its free model while the window is spent.
# usage_window(agent = "opencode", name = "go_five_hour", hours = 5, budget = 12.0, unit = "usd", max = 90)

# max_concurrent in agents() is the global limit on agent processes. A laptop wants 2, a
# build host more. Each login runs one agent at a time on each queue, so a review step and an implement step of one login can run at once. The argument is optional; the default is 2.
# max_review_concurrent is the same limit for the agent steps with edits = False. The two
# limits are separate: an idle review slot does not run implement work. The default is 2.
# max_waiting is the most items that give their place back while they wait for a person, so that other items start. It does not change the limit on agents.
# The default is max_concurrent. 0 means that a waiting item keeps its place.
# max_turns and max_budget_usd cap one agent run, in agentic turns and in dollars. 0 means no cap,
# which is the default. A run that reaches a cap ends the step with the output stop. Both are optional.
# Set max_budget_usd when you set one of the three caps below: a step that a timeout, a cancel or a stop of beehest ends before it reports its whole cost, or whose CLI crashes after it named its session, then counts at this cap when beehest cannot count its tokens, and so does a step that the context cap ends when its CLI reports no cost after the stop (Claude Code from 2.1.346 reports it). Without it the cost of that step is unknown, and the next step does not start. Codex and Gemini have no option to cap the cost: with them, leave it at 0.
# max_run_budget_usd caps the dollars that all agent steps of one item run spend, failed runs included. An agent step does not start when the sum is at or past
# the cap, so the last step can pass it by its own cost (set max_budget_usd to limit that). A child workflow of the run starts its own sum.
# max_tree_budget_usd caps the same sum for the root run and every run it spawns. A spawned run uses the cap of its root. A step that a cap stops waits:
# raise the cap (or set it to 0) and restart beehest to resume it.
# max_week_budget_usd caps the dollars that the agent steps of all items spend in any seven days. A step that started exactly seven days ago counts. The sum reads the ledger, so retention_days does not change it. Two steps that start at once can both start under the cap.
# A round does not start without max_week_budget_usd. For a local model or a subscription, allow_uncapped_rounds = True lets
# a round start with no cap. The other caps do not limit a round, because each step, item run and pass starts its own sum.
# A step can set a lower cap for itself with max_budget_usd in its agent() call.
# context_window_tokens is the context window of the agent model in tokens (default 200000; 0 means unknown). The max_context_percent keyword of an
# agent() call stops the step with the output stop "context" when the context of the run reaches that share of the window.
# The remediation example hands off at 80 percent of the window (the round setting handoff_percent). For a model with a window of 1000000 tokens, set context_window_tokens = 500000: 80 percent is then 400000 tokens.
# review_poll_minutes is the time between two polls of the open pull requests that wait for your
# review or your reply. 0 means no poll, which is the default. The most is 10080 (one week).
# `beehest status` shows the newest poll.
# review_lookback_days is the number of days that the poll looks back for replies to answer. The default is 3. The least is 1. The most is 365.
# per_login is the most agent steps that one login runs at once, in each of the two agent queues. The default is 1. The least is 1. The most is the lower of max_concurrent and max_review_concurrent.
# concurrency is "static" or "adaptive". The default is "static": the agents queue holds max_concurrent.
# With "adaptive", max_concurrent is the ceiling. The limit starts at per_login, adds one agent each minute while every login has room and a phase waits,
# and halves (never below per_login) when a phase ends at a provider limit. beehest status shows the limit.
# retention_days is the age in days at which `beehest run` deletes a finished run with its recorded steps. The default is 7.
# 0 keeps every finished run. The most is 36500. A failed or canceled run is never deleted.
# trace_parent is true or false. The default is false. When true, each agent process gets one TRACEPARENT that names the run and the step, so the spans of one run share a trace id.
# beehest exports no span and passes no exporter setting: the agent CLI exports its own spans.
# reap_leftovers is true or false. The default is true. When true, a step that ends also stops the processes that it left behind, also those that left the process group with setsid.
# This covers agent steps, command steps and the commands that run under the sandbox. A project gate with the sandbox off keeps the kill of the process group only.
# On a host with no systemd user session, the steps and the sandboxed gates keep the kill of the process group only, with one warning in the log. A command step with max_new_processes does not start there.
# Call agents() once.
agents(
    max_concurrent = 2,
    # max_review_concurrent = 2,
    # max_waiting = 2,
    # per_login = 1,
    # concurrency = "static",
    # max_turns = 60,
    # max_budget_usd = 5,
    # max_run_budget_usd = 20,
    # max_tree_budget_usd = 100,
    # max_week_budget_usd = 300,
    # allow_uncapped_rounds = False,
    # review_poll_minutes = 60,
    # review_lookback_days = 3,
    # retention_days = 7,
    # trace_parent = False,
    # reap_leftovers = True,
)

runner(
    name = "claude-a",                  # your own label
    agent = "claude",
    config_dir = "~/.claude-profiles/a",  # one Claude config folder for each login
    # keychain = "beehest-claude-a",       # optional
)

runner(
    name = "claude-b",
    agent = "claude",
    config_dir = "~/.claude-profiles/b",
)

# An OpenCode login. config_dir is the data folder (XDG_DATA_HOME) that holds the OpenCode login and sessions.
# runner(
#     name = "opencode",
#     agent = "opencode",
#     config_dir = "~/.local/share",
# )

# price() declares the dollars for one million tokens of one model, for a CLI that reports tokens and no dollars. model is the model keyword of the step.
# A price of 0 means the model is free, and it also covers earlier steps of that model whose cost is unknown.
# price(model = "opencode/big-pickle", input = 0, output = 0)
