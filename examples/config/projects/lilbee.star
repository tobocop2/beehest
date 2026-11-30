# The project file of lilbee, a second project of this repository. Name it in `beehest run --project lilbee`.
# Copy the file into the config folder of the engine to use it. The gate list is the list of `make check` in the lilbee repository.

project(
    repo = "tobocop2/lilbee",
    tracker = "github",
    forge = "github",
    base_branch = "main",
    gate_steps = {
        "lint": "make lint",
        "license-check": "make license-check",
        "format-check": "make format-check",
        "typecheck": "make typecheck",
        "test": "make test",
        "test-presets": "make test-presets",
        "test-shell": "make test-shell",
    },
    test_report = "reports/*.xml",  # the loader requires it; set the JUnit glob of the lilbee gate when the gate writes a report
)
