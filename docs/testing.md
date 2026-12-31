# Tests of the beehest repository

`make test` runs the tests of `internal/flow` in shards, one `go test` run for each shard, and the other packages in one more run. A local run has 15 shards and starts them all at once. CI takes the number of shards from the recorded times: the `plan` job of `.github/workflows/ci.yaml` runs `make ci-shards`, which gives the smallest multiple of three at which no shard is planned above 60 percent of the limit, and the job matrix for that number. A shard on the runner has taken up to 1.5 times its plan. CI runs the same target in several jobs, and `GO_TEST_SLICE=<job>/<jobs>` picks the runs of one job.

A small machine limits the number of runs at once: `make test GO_TEST_RUNS=2`. Each run then gets the cores of the machine divided by that number. A run that fails does not stop the others, and `make test` fails at the end.

## When CI runs

`.github/workflows/ci.yaml` runs for a push to `main`, for a pull request into `main` and for a start by hand. No job of this workflow runs while the pull request is a draft. "Ready for review" starts a full run on the head at that moment. GitHub starts no run while the pull request has a merge conflict. A push to a pull request that went back to draft starts no job, and it cancels a run that is still in progress.

GitHub counts a skipped job as passed. The checks of a draft are therefore no result. After "Ready for review", wait until the run of the head ends before you read its checks.

## The parts of the command tests

CI divides the tests of `cmd/beehest` into parts, one job each: `CMD_SHARD_COUNT` in `ci.yaml` sets the number. A part is a set of the top-level tests and of the scripts of `testdata/e2e`, and `scripts/cmd-shards.sh` lists them. The units go to the parts in turn, by name, so a new test or script needs no recorded time. A run of a part fails when its report does not hold each of its units. Each part and each flow shard prints its time and its share of `GO_TEST_TIMEOUT`, and warns above two thirds: then raise `CMD_SHARD_COUNT` for a part, or split a long test of a shard. CI gives each flow shard two procs (`GO_TEST_PROCS`), so a shard runs two tests at one time. Each part writes `coverage-cmd-<n>.out`, and `make coverage` merges them. A local `make test` has one part: `cmd/beehest` runs with the other packages.

## How the shards are filled

The file `scripts/flow-test-times.txt` holds the recorded time of each top-level flow test: one line of seconds and name, sorted by name. `scripts/flow-shards.sh` reads the list of tests and this file. It gives each test to the shard with the least planned time, the longest test first.

A test with no line in the file goes after the tests with a line, by name, and counts as the mean recorded time of the listed tests. A line for a test that is no longer listed is ignored. Tests with a time of 0 go to the shards in turn. A new test therefore moves no other test. The same list, the same file and the same number of shards give the same shards on every machine, so the CI jobs agree.

The time of a test is the larger of its own time and the sum of its lowest subtests, those with no subtest of their own. A parent whose subtests call `t.Parallel` reports no time of its own.

## When the file is stale

`make test` fails after the shards end when a listed flow test has no line in the file, whatever its time. It also fails when the file is not sorted by name, and when a line names no test of `internal/flow`: delete that line, or give it the new name of its test. The check reads no time of the run, so it gives the same answer at any load of the host. The message names the command `make test-times-new`.

The pull request that adds a flow test fails, not a later one. To fix it, run `make test-times-new` on a quiet host, and commit `scripts/flow-test-times.txt`. The command runs only the listed tests that have no line, and it adds one line for each. It changes no other line, and the file stays sorted by name. It runs no gate. The time of a new line comes from this scoped run, and a later CI run may replace it (see below). The line only plans the shards.

`make test-times-new` runs the tests in batches of `FLOW_RUN_BYTES` bytes of names (the default is 50000), so a list of thousands of new tests does not reach the limit of one argument. It stops and leaves the file as it is when a test with no line has no time in the reports. A test that the run skips (for example one that needs Postgres on a host without it) gets no line, and the command names it on stderr. Run that test on a host where it does not skip, then run the command again. It also stops when the file is not sorted by name, and it names the first row out of order. Sort the file, then run the command again. To add lines from the report of any other run, run `sh scripts/flow-shards.sh add test-flow-list.log scripts/flow-test-times.txt <report>...`.

`make test` does not compare the time of a shard with its plan. A file that is out of date gives shards of unequal length, and the run takes longer. To replace the times of all tests, record them from a CI run, not from a quiet host: the CI runner has the limit, and some tests run far faster on a quiet host than on the runner. Record the times from two CI runs, and keep the larger time of each test, so that a test that is slow on some runs is planned for its slow time. Download the artifacts `test-results-*` of each run into its own folder. Run `sh scripts/flow-shards.sh times test-flow-list.log scripts/flow-test-times.txt <folder of run 1>/*/reports/junit-flow-*.xml <folder of run 2>/*/reports/junit-flow-*.xml`, with the `test-flow-list.log` of a `make test` run. The command takes the larger time of each test over all the reports. `make test-times` does the same for the reports of one run in `reports/`. A shard on the runner takes about 10 percent more than its plan. The `plan` job adds shards by itself when the recorded times grow. It fails only when one test alone takes more than 75 percent of the limit, which is 810 seconds of 1080. Then split that test. The go test timeout (`GO_TEST_TIMEOUT` in the Makefile) is the one limit on the time of a shard.

## A shard that did not finish

A shard that times out writes no coverage profile. `make coverage` names each missing or empty `coverage-flow-<n>.out` and stops, before it measures anything.
