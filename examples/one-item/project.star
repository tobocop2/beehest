# The project file for examples/one-item/workflow.star. Copy it to <config folder>/projects/<name>.star.
# The items are GitHub issues and the result is a draft pull request, so the project needs the gh CLI and a repository that you can write.

project(
    repo = "your-org/your-repo",  # owner/name of the repository that gets the pull request
    tracker = "github",
    forge = "github",
    base_branch = "main",
    # trusted_authors = {"your-login": 1234567},  # optional; the accounts whose issues, pull requests and comments count as yours, each login with its account number. In the repository of an organization no person is the owner, so list your own account there. `gh api users/your-login --jq .id` prints the number. A listed account can run code on this machine as you: list only an account that you trust as you trust yourself. See docs/design/trust.md, "The accounts that a project trusts"
    sandbox = "on",  # the agent steps and the gate run confined. A gate that downloads modules needs gate_network
    gate = "make check",
    test_report = "reports/*.xml",  # the JUnit XML files that the gate writes; a gate that exits 0 with no test fails. Ignore this folder in git: a report left untracked makes the tree unclean, and the gate refuses it
)
