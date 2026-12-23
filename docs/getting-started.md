# Getting started

The [README quickstart](../README.md#quickstart) gets one run going. This page explains what `beehest init` writes and the settings to check next.

## Install

Pick one way.

```bash
brew install --cask tobocop2/tap/beehest   # macOS
curl -fsSL https://tobocop2.github.io/beehest/install.sh | sh   # macOS and Linux, no package manager
yay -S beehest-bin   # Arch Linux, from the AUR
docker run --rm ghcr.io/tobocop2/beehest:0.1.0-alpha.10 --version   # any platform with Docker
nix profile install github:tobocop2/beehest   # Linux and macOS with Nix
```

The image tag `latest` exists only from the first stable release. Run `beehest version` to see the version of your build.

## One program

beehest is one executable under 100 MB. The Starlark interpreter, SQLite and the durable engine are built in, so there is no server to run.

The state is in SQLite by default. To keep it in Postgres, set `BEEHEST_DATABASE_URL` to a `postgres://` address.

## What `beehest init` writes

`beehest init` writes the project file `projects/<name>.star` into the config folder (`$BEEHEST_CONFIG`, else `~/.config/beehest`). It writes `workflow.star` and `prompts/` into the repository.

Each review of that workflow reads the whole change of the item: the diff from the base branch to the head that passed the gate. A review after a fix reads the same range, not only the fix. If you made your files with an earlier version, copy `workflow.star` and `prompts/review.md` from [`examples/local`](../examples/local).

`beehest init` never replaces a file. If one of them exists, it names the file and writes nothing.

Set the gate to the test command of your repository with `--gate`, or edit the project file. Run `beehest init --help` for the other flags.

`beehest init` also writes the editor stubs of the builtins into `stubs/` of the config folder. The stubs are generated. `beehest run`, `beehest round continue`, `beehest round restart` and `beehest serve` replace them when the binary changes.

## Pick your agent

The runner names the agent and the folder that holds its login. Write the one line for your agent into `runners.star` in the config folder. The four lines below are alternatives, not a set.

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

## Set the repository

If the project file sets a `github` tracker, or a `github`, `forgejo` or `gitea` forge, also set `repo = "owner/name"`. `beehest check config` exits 2 without it.

## After the run

The result is a branch named `fix-login` in your repository. If the run stops, run the same command again. `beehest status` lists the runs and the questions that wait for you.

## Next

- [Examples](examples.md) lists the settings of each example workflow.
- [Why beehest](why-beehest.md) compares beehest with a central agent.
- [Architecture](architecture.md) describes the packages and the durable loop.
