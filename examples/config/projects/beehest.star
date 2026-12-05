# The project file of beehest itself. Name it in `beehest run --project beehest`.
# Copy the file into the config folder of the engine to use it. The steps are the gate of this repository: `make check` and the secret scan.

project(
    repo = "tobocop2/beehest",
    tracker = "github",
    forge = "github",
    base_branch = "main",
    gate_steps = {
        "check": {"command": "export PATH=$HOME/go/bin:/usr/local/go/bin:$PATH && make check", "report": "reports/*.xml"},
        "secret-scan": {"command": "export PATH=$HOME/go/bin:$PATH && sh scripts/secret-scan.sh", "timeout": "5m"},  # the engine runs no scan: this step is the scan. It reads BEEHEST_BASE_SHA and scans the commits that the head adds to the base
    },
    # A head cannot change the program of the gate. The scripts, the coverage config and the files that gitleaks reads stay as the base has them.
    gate_program = ["scripts/", ".go-test-coverage.yml", ".gitleaks.json", ".gitleaks.toml", ".gitleaksignore"],
)
