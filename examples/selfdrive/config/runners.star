# The logins and limits of the round. Copy this file to <config folder>/runners.star, and log in once for each folder:
#   CLAUDE_CONFIG_DIR=<config_dir> claude
# examples/config/runners.star explains each argument.

# No new step starts on a login above these shares of its usage windows.
pool(five_hour = 85, seven_day = 90)

# One login runs per_login agents in each queue: three that edit and three that review.
# The first three caps stop an agent that loops. Each is far above honest work, so a step that reaches one needs a person.
agents(
    max_concurrent = 3,
    max_review_concurrent = 3,
    per_login = 3,
    max_turns = 1000,  # for one agent step. The longest of 1364 agent runs on this repository took 504 turns
    max_budget_usd = 50,  # for one agent step. A step that a crash or a stop of beehest ends counts at this cap. An estimate
    max_run_budget_usd = 200,  # for all steps of one item, at the prices of the API, also with a subscription. An estimate
    max_week_budget_usd = 1000,  # for all items in seven days. A round does not start without it. An estimate
)

runner(name = "claude", agent = "claude", config_dir = "~/.claude")
