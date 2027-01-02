# Remediation example

`workflow.star` runs the remediation method. Its `command` steps call `remedy`, the tool in `tools/cmd/remedy`. The beehest release does not hold `remedy`.

## Build the tool

From the source checkout, run `make remedy`. The command writes `bin/remedy` in the checkout. It installs nothing outside the checkout. `make build` does not make `bin/remedy`. Run `make test-examples` to run the tests of the examples.

## Set up the project file

Edit the project file. Set `base_branch`, `tracker`, `test_report` and `gate`. If `tracker` is `"github"`, or `forge` is `"github"`, `"forgejo"` or `"gitea"`, also set `repo = "owner/name"`. In `vars`, set the `round` keys `base`, `next_base`, `label`, `merge`, `owner`, `lane_cap` and `fix_rounds`. `lane_cap` limits how many lanes work at once. A lane that waits for an answer and gave its place back does not count. To limit how often a lane starts, set the project key `lane_start_gap_minutes`. Run `beehest check config` until it exits 0.

Add the host keys: `build_host`, and a `host(...)` block with `provider = "skypilot"`, `disk_floor_gb`, `setup_command` and `skypilot = skypilot(cloud, region, instance_type, disk_size_gb, spot)`.

Name the programs that your `gate` and your `mutation_command` call in the key `needs`, such as `needs = {"programs": ["git", "gremlins", "jq"]}`. If the gate command sets its own `PATH`, give the same text as `setup`. `beehest doctor` and the run then report a program that the gate host does not have, before the first agent step.

Add the label of the round to an issue by its number.

## Run the round

A round does not start without `max_week_budget_usd` or `allow_uncapped_rounds = True` in `agents()` of `runners.star`.

A `command` step finds `remedy` on the `PATH` of the beehest process. Start the round with the `bin` folder of the checkout first on the `PATH`:

    make remedy
    PATH="$PWD/bin:$PATH" beehest run round/<base> <project> --workflow examples/remediation/workflow.star

`<base>` is the base branch of the round, and `<project>` is the project file of the round. Its `vars.round` entry sets the round (see `docs/examples.md`). The item `round/<base>` must exist: add it with `beehest item add <project> round/<base> --title "The round" --body-file <file>`.

## Run two streams with one merger

To share one base between streams, set `vars.round.streams` and `vars.round.merge_stream` in place of `label` and `merge`. Start each stream as the item `stream/<name>/<base>`. A stream that does not merge hands each approved pull request to the merging stream. The merging stream reviews and gates it again, then lands it. `docs/design/configuration.md` lists the settings.

## Credentials and the round branch

The round calls `merge` for the batch. A project file with no `credentials` key keeps the guards of a project with no writer. If the round branch requires `beehest/gate` or `beehest/review`, `merge` refuses and says that the project needs credentials. With a `writer` entry in `credentials`, `merge` refuses unless the round branch requires a pull request and both statuses (docs/design/trust.md, section "The ruleset"). The `writer` names a keychain entry. The project file never holds the token. Add the entry before you post the ruleset on `integration/**`.

If `beehest serve` runs the engine (see `docs/serve.md`), start that engine with the same `PATH`. `beehest run` then gives the item to it, and the steps use the `PATH` of the engine.

If `remedy` is not on the `PATH`, the step ends with exit code 127 and the message "remedy: command not found".
