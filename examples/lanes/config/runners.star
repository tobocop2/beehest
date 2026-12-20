# The logins and limits of the lanes example. Copy it to your config folder, and log in once for each folder:
#   CLAUDE_CONFIG_DIR=<config_dir> claude

# At most four agent processes at once: the same number as LANE_CAP in workflow.star.
agents(max_concurrent = 4)

# Two logins. The pool picks one for each step. Set REVIEW_RUNNER=claude-b to make the review step use the second login.
runner(name = "claude-a", agent = "claude", config_dir = "~/.claude-profiles/a")
runner(name = "claude-b", agent = "claude", config_dir = "~/.claude-profiles/b")
