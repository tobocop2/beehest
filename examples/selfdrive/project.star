# The project file that lets beehest work on its own queue. Copy it to <config folder>/projects/beehest.star and change each value that the README lists.
# The workflow is examples/remediation/workflow.star, with no change. This file holds what is specific to the repository: the gates, the build host and the rules for the agents.

# The PATH of each command on the build host. A job of the host does not read the login profile.
_TOOLS = "export PATH=$HOME/go/bin:/usr/local/go/bin:$PATH && "

# The time limit of each test run of make check, for the item gate of a head with no base and for the batch gate. The default of the Makefile fits a CI job that runs
# one sixth of the suite. This value is an estimate for a host with four cores that runs all of it: six CI jobs of up to 20 minutes, with room.
_FULL_GATE = "export GO_TEST_TIMEOUT=180m && "

project(
    repo = "tobocop2/beehest",
    tracker = "github",
    forge = "github",
    base_branch = "main",
    # The gate of one item: what the head changes, and no more. The full gate runs once for the batch, see union_gate below.
    # The key gate_program is not set, because the first items change files in scripts/, and a gate program refuses such a head.
    # The review of each head and the person who merges are the guard. Set gate_program = ["scripts/", "examples/selfdrive/scripts/", ".go-test-coverage.yml"] for a round with no such item.
    gate = _TOOLS + _FULL_GATE + "sh examples/selfdrive/scripts/item-gate.sh",
    # The programs that the two gates and the mutation command call. beehest looks for them on the build host before the first agent step.
    needs = {
        "programs": ["git", "make", "go", "golangci-lint", "gotestsum", "go-test-coverage", "deadcode", "govulncheck", "gremlins", "gitleaks", "ai-rulez", "yq", "jq", "curl", "sha256sum"],
        "setup": _TOOLS,
    },
    test_report = "reports/*.xml",
    build_host = "build-host",  # the alias of a Linux machine in your ssh config
    host = host(
        provider = "ssh",
        credentials = "none",  # the host runs the code of the heads, so it gets no key and no agent of yours
        disk_floor_gb = 25,
        stale_minutes = 200,  # make test prints the log of a run when the run ends, so this is above GO_TEST_TIMEOUT
        gate_slots = 1,
        slots = {"mutation": 1},
        target_load = 1.0,  # no job starts while the load for each core is above this
        max_memory_pressure = 20,
        ssh = ssh(address = "build-host.example"),
    ),
    vars = {
        "review_skill": "your-review-skill",  # put the name of your own review skill here
        # The workflow adds the base ref as the last word, which is $0 of the shell.
        "mutation_command": ["sh", "-c", _TOOLS + "exec sh scripts/mutation-pr.sh \"$0\""],
        "conventions": [".ai-rulez/rules/"],
        "brief_rules": [
            "Find the root cause before a fix. Write the failing test first, and show that it fails at the base.",
            "Run only the tests that your change reaches. For internal/flow and cmd/beehest, name each test with -run. Never run the whole suite, make test, make coverage or make check: the batch runs them once.",
            "Cover each line that you change.",
            "When you add a test to internal/flow, run make test-times-new and commit the rows that it adds to scripts/flow-test-times.txt.",
            "Name in the report each test that you did not run.",
            "Fix a small finding on your own branch. Write each other finding in the report, and do not widen the item.",
        ],
        "limits": [
            "Start no subagent.",
            "Never lower the coverage, skip a test or widen a time limit to get a green gate.",
            "Stage each file by its path. Never run git add -A, git add . or git commit -a.",
            "Never stop a process that you did not start.",
            "Write no credential, host name, user name or private folder into a file, a commit or a text.",
        ],
        "traps": [
            "A timing test that fails on a loaded machine gives no verdict. Run it again alone.",
        ],
        "round": {
            "base": "integration/self-1",  # a branch that no other round uses
            "owner": "your-login",
            "owner_email": "your-commit-email",
            "items": ["1722", "1747", "1761"],  # a fixed list: the round starts no other issue
            "lane_cap": 3,
            "fix_rounds": 5,
            "requeue_minutes": 240,  # the list is fixed, and each read of the queue runs an agent. The round also reads it when a run ends
            "escalate_after": 3,  # a fresh agent on the model of the step fix_late takes the fourth round
            "merge": True,
            "hand_off": True,  # the round gates the union and marks the pull requests ready. You merge them
            "union_gate": ["sh", "-c", _TOOLS + _FULL_GATE + "make check"],
            "issue_headings": ["## Problem", "## How this was found", "## Solution"],
        },
    },
)
