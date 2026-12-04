# The project file for examples/opencode-local/workflow.star. Copy it to <config folder>/projects/<name>.star.
# The items are GitHub issues and the result is a draft pull request, so the project needs the gh CLI and a repository that you can write.

project(
    repo = "your-org/your-repo",  # owner/name of the repository that gets the pull request
    tracker = "github",
    forge = "github",
    base_branch = "main",
    sandbox = "off",  # the agent steps run with no sandbox and with the rights of your user. A confined OpenCode step can reach the provider of its runner now, but this example has not tried it
    gate = "make check",
    test_report = "reports/*.xml",  # the JUnit XML files that the gate writes; a gate that exits 0 with no test fails. Ignore this folder in git: a report left untracked makes the tree unclean, and the gate refuses it
)
