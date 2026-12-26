# The project of the Codex run. Copy it to <config folder>/projects/<name>.star and set `source`.

project(
    source = "~/work/your-repo",  # the repository that gets the branch
    base_branch = "main",
    sandbox = "off",  # beehest has no sandbox for Codex. Codex keeps its own sandbox, and the gate runs with no sandbox.
    gate = "grep -qx hello HELLO.md",  # the gate of the small item of the guide. Put the check of your project here.
    vars = {"runner": "codex-local", "model": "gpt-5-codex"},  # LiteLLM sends every model name to the local model
)
