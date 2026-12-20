# The project file for examples/lanes/workflow.star. Copy it to <config folder>/projects/<name>.star and change the values that name your repository.
# The host "build" is an ssh host at localhost, so this example needs no cloud machine. A real project names its own build machine.

project(
    repo = "your-org/your-repo",
    tracker = "local",
    source = "https://github.com/your-org/your-repo.git",  # a git URL: the host "build" cannot read a path on this machine
    sandbox = "on",
    base_branch = "main",
    gate = "make check",
    test_report = "reports/*.xml",
    build_host = "build",
    # One test job at a time on the host: a lane that wants the slot waits in the queue of the class "test".
    host = host(
        provider = "ssh",
        disk_floor_gb = 20,
        slots = {"test": 1},
        ssh = ssh(address = "localhost"),
    ),
)
