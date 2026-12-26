# The project of the Gemini run. Copy it to <config folder>/projects/<name>.star and set `source`.

project(
    source = "~/work/your-repo",  # the repository that gets the branch
    base_branch = "main",
    sandbox = "on",  # each agent step and the gate run in the sandbox. A step reaches the port of the model server and needs no network line.
    sandbox_read = [],  # if the Gemini CLI, Node.js or git is installed below your home folder, name those folders here
    gate = "grep -qx hello HELLO.md && mkdir -p reports && echo '<testsuite tests=\"1\"><testcase name=\"hello\"/></testsuite>' > reports/gate.xml",  # the gate of the small item of the guide. Put the check of your project here.
    test_report = "reports/*.xml",  # the JUnit XML files that the gate writes; a gate that exits 0 with no test fails. Ignore this folder in git
    vars = {"runner": "gemini-local", "model": "gemini-2.5-pro"},  # LiteLLM sends every model name to the local model
)
