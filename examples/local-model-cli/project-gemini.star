# The project of the Gemini run. Copy it to <config folder>/projects/<name>.star and set `source`.

project(
    source = "~/work/your-repo",  # the repository that gets the branch
    base_branch = "main",
    sandbox = "on",  # each agent step and the gate run in the sandbox. A step reaches the port of the model server and needs no network line.
    sandbox_read = [],  # if the Gemini CLI or Node.js is installed below your home folder, name those folders here
    gate = "grep -qx hello HELLO.md",  # the gate of the small item of the guide. Put the check of your project here.
    vars = {"runner": "gemini-local", "model": "gemini-2.5-pro"},  # LiteLLM sends every model name to the local model
)
