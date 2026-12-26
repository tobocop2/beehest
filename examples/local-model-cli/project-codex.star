# The project of the Codex run. Copy it to <config folder>/projects/<name>.star and set `source`.

project(
    source = "~/work/your-repo",  # the repository that gets the branch
    base_branch = "main",
    sandbox = "off",  # beehest has no sandbox for Codex. Codex keeps its own sandbox, and the gate runs with no sandbox.
    gate = "grep -qx hello HELLO.md && mkdir -p reports && echo '<testsuite tests=\"1\"><testcase name=\"hello\"/></testsuite>' > reports/gate.xml",  # the gate of the small item of the guide. Put the check of your project here.
    test_report = "reports/*.xml",  # the JUnit XML files that the gate writes; a gate that exits 0 with no test fails. Ignore this folder in git
    vars = {"runner": "codex-local", "model": "gpt-5-codex"},  # LiteLLM sends every model name to the local model
)
