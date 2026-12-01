# Tests of the beehest repository

`make test` runs the tests of `internal/flow` in 12 shards, one `go test` run for each shard, and the other packages in one more run. CI runs the same target in several jobs, and `GO_TEST_SLICE=<job>/<jobs>` picks the runs of one job.

## How the shards are filled

The file `scripts/flow-test-times.txt` holds the recorded time of each top-level flow test: one line of seconds and name, sorted by name. `scripts/flow-shards.sh` reads the list of tests and this file. It gives each test to the shard with the least planned time, the longest test first.

A test with no line in the file goes after the tests with a line, by name, and counts as the mean recorded time of the listed tests. A line for a test that is no longer listed is ignored. A new test therefore moves no other test. The same list and the same file give the same shards on every machine, so the CI jobs and the gate host agree.

The time of a test is the larger of its own time and the sum of its direct subtests. A parent whose subtests call `t.Parallel` reports no time of its own.

## When the file is stale

`make test` fails in two cases, after the shards end. Both messages name the command `make test-times`.

- A test ran 30 seconds or more and has no line in the file.
- The tests of one shard took more than 12 percent over the planned time of a shard, in quiet seconds. The planned time of the run is the mean, over the shards, of the recorded times of the tests that ran. The check divides the time of each shard by the load of the run. The load is the median, over the shards, of the measured time divided by the planned time, and never below 1. A run on a busy host passes. One shard or one test that is off its recorded time fails. With fewer than 3 shards the load is 1. `FLOW_MARGIN_PERCENT` in the Makefile sets the 12.

The pull request that causes the case fails, not a later one. To fix it, run `make test` to the end, then run `make test-times`, and commit `scripts/flow-test-times.txt`. `make test-times` is the only writer of the file. It stops and leaves the file as it is when a listed test has no time in the reports.

## A shard that did not finish

A shard that times out writes no coverage profile. `make coverage` names each missing or empty `coverage-flow-<n>.out` and stops, before it measures anything.
