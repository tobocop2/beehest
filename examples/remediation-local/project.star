# The project file of examples/remediation-local/workflow.star, set for beehest itself. Copy it to <config folder>/projects/beehest.star.
# The items are GitHub issues of tobocop2/beehest, and the result is a draft pull request, so the project needs the gh CLI and a login that can write the repository.

project(
    repo = "tobocop2/beehest",
    tracker = "github",
    forge = "github",
    base_branch = "main",
    # The agent steps run OpenCode under the sandbox enforcer of the project. No real local model has run under it yet: #1684 tracks the proof.
    sandbox = "on",
    # The gate of this repository: `make check` and the secret scan, as in examples/config/projects/beehest.star.
    gate_steps = {
        "check": {"command": "export PATH=$HOME/go/bin:/usr/local/go/bin:$PATH && make check", "report": "reports/*.xml"},
        "secret-scan": {"command": "export PATH=$HOME/go/bin:$PATH && sh scripts/secret-scan.sh", "timeout": "5m"},
    },
    # A head cannot change the program of the gate.
    gate_program = ["scripts/", ".go-test-coverage.yml", ".gitleaks.json", ".gitleaks.toml", ".gitleaksignore"],
    # The gate, the red test at the base, the mutation run and the caller list run on this machine over ssh. Set the alias of your build machine.
    build_host = "build-box",
    host = host(
        provider = "ssh",
        disk_floor_gb = 50,
        slots = {"mutation": 1},
    ),
    vars = {
        # The mutation command runs on the build host with the base ref as its last word. It tests only the changed lines.
        "mutation_command": ["sh", "scripts/mutation-pr.sh"],
        "round": {
            # Move a step to another model. A step that sets a model or a runner names its family, and review may not share a family with plan, implement or fix.
            # For example: {"review": {"model": "opus", "runner": "", "family": "claude"}}. An empty runner lets the pool pick a Claude Code login.
            "steps": {},
            # At most 10 rules. The review pass `conventions` asks the reviewer about each one with yes or no. Put a rule that a linter can check in the gate.
            "conventions": [
                "A Go test name has the form Test<Subject>_<Behavior>, and the behavior is what the body checks.",
                "An error text that a user reads names the problem and the fix, and no internal function name.",
                "A method value, such as a prompt or a model name, lives in a workflow file and never in a Go constant.",
                "No new nolint comment appears without a reason on the same line.",
                "A doc comment says what the code does, not the history of the change.",
            ],
            # The ledger of `remedy admit`. Empty turns the admission step off. When set, also set acceptance and base_result, as in examples/remediation.
            "ledger_dir": "",
        },
    },
)
