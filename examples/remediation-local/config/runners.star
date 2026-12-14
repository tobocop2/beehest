# The runners file of examples/remediation-local. Copy it to <config folder>/runners.star.
# Two runners run OpenCode: `local` for the writer steps and `local-review` for the review step. OpenCode reports no usage, so the pool never picks them: each agent call names its runner.
# Each runner has its own config_dir, because one lilbee server answers for one chat model only (tobocop2/lilbee#2207). The file opencode/opencode.json in each folder points at the server of that model.
# The file has no pool() call and keeps the default static limit, because a local model has no usage window and one GPU runs one step at a time.

agents(
    max_concurrent = 1,
)

# config_dir is the folder that beehest gives to OpenCode as XDG_DATA_HOME. It must be a folder that exists. A step in the sandbox reads opencode/opencode.json from it.
runner(
    name = "local",
    agent = "opencode",
    config_dir = "~/.local/share/beehest-writer",
)

runner(
    name = "local-review",
    agent = "opencode",
    config_dir = "~/.local/share/beehest-reviewer",
)
