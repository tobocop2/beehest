#!/bin/sh
# Run the SkyPilot adapter against the real sky command and a real cloud machine. `make test-real-sky` runs this script. `make check` never does.
#
# The run is paid: it launches one cluster with a 10 GB disk. The cluster deletes itself after 5 idle minutes, and the script runs `sky down` on every exit, also on a signal: the trap is set before the test starts.
# Variables: GOTESTSUM is the path of gotestsum (default: gotestsum on the path). REAL_SKY_RUN is the -run pattern (default ^TestRealSkyPilot$).
# Cloud access comes from the environment of the caller, as for any sky command, for example CLOUDSDK_ACTIVE_CONFIG_NAME.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
pattern=${REAL_SKY_RUN:-^TestRealSkyPilot\$}
gotestsum=${GOTESTSUM:-gotestsum}
cluster=beehest-real-sky-$$
testpid=
log=

if ! command -v sky >/dev/null 2>&1; then
	echo "real-sky: sky is not on the path: install SkyPilot first"
	exit 1
fi

# descendants prints the pid of every child, grandchild and so on of the pid in $1.
descendants() {
	for child in $(ps -A -o pid= -o ppid= | awk -v parent="$1" '$2 == parent { print $1 }'); do
		echo "$child"
		descendants "$child"
	done
}

# stop ends the test run and deletes the cluster. It runs on every exit.
stop() {
	trap - EXIT
	# make and timeout each send the signal again. A second signal must not end the cleanup.
	trap '' HUP INT TERM
	if [ -n "$testpid" ]; then
		# The adapter starts each sky call in its own process group, so a signal to the group of the test misses a running sky launch.
		# Collect every descendant first, then stop them all before sky down: a live launch would create the cluster after the delete.
		victims="$testpid $(descendants "$testpid")"
		# shellcheck disable=SC2086 # the pids are plain numbers, one word each
		kill -TERM $victims 2>/dev/null || true
		sleep 2
		# shellcheck disable=SC2086
		kill -KILL $victims 2>/dev/null || true
	fi
	if [ -n "$log" ]; then
		rm -f "$log"
	fi
	timeout 600 sky down -y "$cluster" >/dev/null 2>&1 || true
	echo "real-sky: cluster $cluster deleted, or it was never created"
}
trap stop EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

echo "real-sky: sky $(timeout 60 sky --version 2>&1 | head -n 1)"
echo "real-sky: this run launches the cluster $cluster on a real cloud and costs money"

log=$(mktemp)
cd "$root"
BEEHEST_REAL_SKY=1 BEEHEST_REAL_SKY_CLUSTER="$cluster" \
	timeout 3600 "$gotestsum" --format standard-verbose -- -count=1 -timeout 55m -run "$pattern" ./internal/realtools/ >"$log" 2>&1 &
testpid=$!
rc=0
wait "$testpid" || rc=$?
testpid=
cat "$log"

passed=$(grep -c -- '--- PASS: ' "$log" || true)
echo "real-sky: $passed tests passed"
if [ "$rc" -eq 0 ] && [ "$passed" -eq 0 ]; then
	echo "real-sky: the run executed no test"
	exit 1
fi
exit "$rc"
