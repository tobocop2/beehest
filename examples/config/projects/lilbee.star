# The project file of lilbee, a project of another repository. Name it in `beehest run --project lilbee`.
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
        "test": {"command": "make test", "report": "reports/*.xml"},  # the loader needs one step with a report: the JUnit glob of the step that runs the tests. Set the glob that the lilbee gate writes. Until then a local gate that exits 0 fails
        "test-presets": "make test-presets",
        "test-shell": "make test-shell",
    },
    # The gate runs in the sandbox. These keys open what the Makefile of lilbee needs, and no more.
    # The uv folders are the defaults of uv on Linux and macOS: https://docs.astral.sh/uv/reference/storage/
    gate_network = ["pypi.org", "files.pythonhosted.org"],  # `make license-check` needs the network (Makefile line 13), and `uv run` in each recipe resolves packages from the index
    sandbox_read = ["~/.local/bin", "~/.local/share/uv", "~/.cache/uv"],  # the uv program, its interpreter builds and its cache; every recipe starts `uv run` (Makefile lines 41 and 91)
    gate_allow_write = ["~/.cache/uv"],  # uv writes its package cache there
)
