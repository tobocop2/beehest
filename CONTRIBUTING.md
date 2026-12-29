# Contributing

## Build

beehest needs Go 1.27 and Make.

```bash
make setup    # install the Go tools and generate the agent files
make check    # the full gate, the same as CI
make build    # write bin/beehest only
make remedy   # write bin/remedy, the tool of the remediation example
make test-examples   # run the tests of the examples folder
```

## macOS code

`make check` runs on Linux and cannot compile the macOS code. A change under `internal/sandbox/seatbelt` must pass `make check-darwin` on a Mac before it merges. That target runs the Seatbelt tests and the contract suite under the real `sandbox-exec`.

## Release checklist

Run `make test-real-tools BEEHEST_REAL_ROUND=1` and read it green before you tag. The command runs the sandbox round on the sandbox repository `tobocop2/beehest-real-tools`.

The command installs the pinned gh 2.101.0, bd 1.3.2 and claude 2.1.285. It also installs OpenCode 1.19.5 and 2.6.7, and runs the tests of the real OpenCode on each. Set `GH_TOKEN` and `CLAUDE_CODE_OAUTH_TOKEN` for the rows that need them. A row without its token skips and names the token. A tool that is missing or not at its pin fails the run before any row starts, and the run ends with a line `DONE <n> tests, <m> skipped`. The install needs node 22 or newer with npm.

Run `make test-real-slurm` to prove the Slurm adapter against a real Slurm. The command needs Docker. It starts the container `giovtorres/slurm-docker`, pinned by digest, runs the adapter over ssh against it, and removes the container on every exit, also after a signal. `REAL_SLURM_RUN` sets the `-run` pattern. `make check` does not run it.

Run `make test-real-sky` to prove the SkyPilot adapter against the real `sky` command. The command needs SkyPilot and access to a cloud, and it costs money: it launches one cluster with a 10 GB disk. The cluster deletes itself after 5 idle minutes, and the script runs `sky down` on every exit. `REAL_SKY_RUN` sets the `-run` pattern. Without `BEEHEST_REAL_SKY=1` the test skips and calls no sky command. `make check` does not run it.

The gh contract in `internal/ghcontract` holds the fields and flags of gh 2.101.0. `make check` tests every call of beehest against it without a token. When you change the gh pin, run the real-tools suite: it fails when the table differs from the new gh. Then refresh the table and the checksum in `scripts/install-real-tools.sh`.
