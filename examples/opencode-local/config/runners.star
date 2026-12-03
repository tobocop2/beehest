# The runners file of examples/opencode-local. Copy it to <config folder>/runners.star.
# One runner runs OpenCode. OpenCode reports no usage, so the pool never picks it: each agent call of the workflow names this runner with runner = "local".
# The file has no pool() call and keeps the default static limit, because a local model has no usage window and one GPU runs one step at a time.

agents(
    max_concurrent = 1,
)

# config_dir is the folder that beehest gives to OpenCode as XDG_DATA_HOME. It must be a folder that exists.
runner(
    name = "local",
    agent = "opencode",
    config_dir = "~/.local/share",
)
