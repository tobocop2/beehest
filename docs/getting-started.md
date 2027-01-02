# Getting started

This page takes you from the install to a first run. Then it explains what `beehest init` writes and the settings to check next.

## Install

Pick one way.

A project on GitHub also needs [`gh`](https://cli.github.com) 2.94.0 or newer. `beehest doctor` and the start of a run refuse an older one.

```bash
brew install --cask tobocop2/tap/beehest   # macOS
curl -fsSL https://tobocop2.github.io/beehest/install.sh | sh   # macOS and Linux, no package manager
docker run --rm ghcr.io/tobocop2/beehest:0.1.0-alpha.20 --version   # any platform with Docker
nix --extra-experimental-features 'nix-command flakes' profile install github:tobocop2/beehest/v0.1.0-alpha.20   # Linux and macOS with Nix
go install github.com/tobocop2/beehest/cmd/beehest@latest   # Linux and macOS with Go 1.27 or later
```

The install script also puts the licence files of the release into `share/licenses/beehest`, beside the folder of the program. The image holds them in `/usr/share/licenses/beehest`, with the list of its Alpine packages.

`go install` works for each release after 0.1.0-alpha.13. It puts `beehest` into the `bin` folder of `go env GOPATH`, or into `GOBIN` if you set it. Put that folder on your `PATH`.

On Arch Linux, use the install script. The AUR package `beehest-bin` comes with the first stable release. The Homebrew cask is for macOS only.

The image holds `git` and `ssh`, and each release after 0.1.0-alpha.12 also holds `make`. It holds no agent program: to run agent steps in a container, build your own image on top of this one and add the agent CLI.

On Linux amd64 with snap, each release after 0.1.0-alpha.12 also holds `beehest_linux_amd64.snap`. Download it and `beehest_linux_amd64.snap.sha256` from the release page, check the file with `sha256sum -c beehest_linux_amd64.snap.sha256`, and run `sudo snap install ./beehest_linux_amd64.snap --dangerous --classic`. snapd calls a file install `--dangerous` because the store did not sign it, and it does not update by itself.

The image tag `latest` exists only from the first stable release. Run `beehest version` to see the version of your build.

## Your first run

You need [Claude Code](https://claude.ai/code), [Codex](https://github.com/openai/codex), the [Gemini CLI](https://github.com/google-gemini/gemini-cli) or [OpenCode](https://opencode.ai), logged in, and a git repository.

```bash
cd ~/work/myrepo                  # the top folder of your git repository
beehest init --agent claude       # writes runners.star, the project file, workflow.star and prompts/
beehest doctor                    # checks the tools and the login

beehest check workflow --dry-run  # walk the workflow, no agent calls
beehest item add myrepo fix-login --title "Fix the login" --body-file task.md
beehest run fix-login             # no --workflow: run reads workflow.star in this folder
```

The result is a branch named `fix-login` in your repository. `beehest status` lists the runs and the questions that wait for you.

- If the run is interrupted, run the same command again.
- If it fails, run `beehest resume fix-login` and then `beehest run fix-login`. The run goes on from its last finished step.
- To start a new run instead, run `beehest cancel fix-login` and then `beehest run fix-login`.
- To change the task, run `beehest item edit myrepo fix-login --body-file task.md`, or give `--title`. The next run reads the new text. A run that already read the task keeps the old text: run `beehest cancel fix-login` and then `beehest run fix-login`.
- The commands in the messages of beehest do not name the config folder. If you gave `--config <folder>`, add it to them too, or set `BEEHEST_CONFIG`.

After the setup, you can also do this from the chat of your agent: see the commands for [Claude Code](claude-code-plugin.md), [Codex](codex-commands.md) and [OpenCode](opencode-commands.md).

## One program

beehest is one executable under 100 MB. The Starlark interpreter, SQLite and the durable engine are built in, so there is no server to run.

The state is in SQLite by default. To keep it in Postgres, set `BEEHEST_DATABASE_URL` to a `postgres://` address.

## What `beehest init` writes

`beehest init` writes the project file `projects/<name>.star` into the config folder (`$BEEHEST_CONFIG`, else `~/.config/beehest`). It writes `workflow.star` and `prompts/` into the repository. A config folder with no `runners.star` gets one with a runner of your agent.

Each review of that workflow reads the whole change of the item: the diff from the base branch to the head that passed the gate. A review after a fix starts at the same commit, not at the fix, and the head moves with the fix. If you made your files with an earlier version, copy `workflow.star` and `prompts/` from [`examples/local`](../examples/local). If an item is running, let it end or cancel it before you copy the files. A run that stopped on the new prompt continues with `beehest resume <item> --on-this-file`.

`beehest init` never replaces a file. If one of them exists, it names the file and writes nothing.

The gate is `make check`, and it must write JUnit XML to `reports/*.xml`. The repository must ignore the report folder, so add `reports/` to `.gitignore`. A repository with no `make check` needs `--gate` and `--test-report`, or `beehest init` writes nothing. Run `beehest init --help` for the other flags.

The workflow runs the gate before the first agent step. If the gate cannot run, or if it fails on the base branch, the run stops and starts no agent. After you repair the base branch, start the item again with the commands in the error. An item with no commit of its own moves to the new base. If you amended or rebased the base branch, the item cannot move: add a new item with `beehest item add`, and run that item.

If your repository already has a branch with the id of the item, and the run does not start with its commits, the run stops before the first agent step. The message says how to keep those commits and start again.

`beehest init` sets no dollar cap. To limit what a run spends, set `agents(max_run_budget_usd = 5)` in `runners.star`: a run that has spent that much starts no new step. A [round](design/durable-loop.md#a-round-needs-a-cap) does not start until you set `max_week_budget_usd` there. With a local model or a subscription, you can set `allow_uncapped_rounds = True` instead.

With Claude Code or OpenCode, set `max_budget_usd` too: it caps one step, and it lets the run cap count a step that a crash ended. Do not set it with Codex or Gemini: these programs have no option to cap the cost, so the step does not start. With these two, the run cap also needs a [`price(...)`](design/configuration.md#price) line for your model.

`beehest init` also writes the editor stubs of the builtins into `stubs/` of the config folder. The stubs are generated. `beehest run`, `beehest round continue`, `beehest round restart` and `beehest serve` replace them when the binary changes.

## Pick your agent

The runner names the agent and the folder that holds its login. `beehest init` takes the agent of `--agent`, else the default agent of `runners.star`, else the one agent CLI on `PATH`. It writes the runner line into a new `runners.star`. The lines below are a reference for a second login or another agent.

```starlark
runner(name = "claude", agent = "claude", config_dir = "~/.claude")
runner(name = "codex", agent = "codex", config_dir = "~/.codex")
runner(name = "gemini", agent = "gemini", config_dir = "~")
runner(name = "opencode", agent = "opencode", config_dir = "~/.local/share")
```

- Claude Code: `~/.claude` is the login folder of Claude Code.
- Codex: `~/.codex` holds the Codex login.
- Gemini: `~` holds `.gemini`, which holds the Gemini login.
- OpenCode: `~/.local/share` is the data folder that holds the OpenCode login.

With Codex, Gemini or OpenCode, name a model: `beehest init --agent codex --model <name>`. To see the names, type `/model` in Codex or Gemini, or run `opencode models`.

Codex and Gemini are new. The adapters are built and tested, but no run with a hosted model has proved them yet. See [agent runs](design/agent-runs.md).

## Set the repository

If the project file sets a `github` tracker, or a `github`, `forgejo` or `gitea` forge, also set `repo = "owner/name"`. `beehest check config` exits 2 without it.

## Next

- [Examples](examples.md) lists the settings of each example workflow.
- [Why beehest](why-beehest.md) compares beehest with a central agent.
- [Architecture](architecture.md) describes the packages and the durable loop.
