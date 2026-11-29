#!/bin/sh
# Run the Slurm adapter against a real Slurm in a container. `make test-real-slurm` runs this script. `make check` never does.
#
# The container is the all-in-one image of giovtorres/slurm-docker (slurmctld, slurmd, slurmdbd with MariaDB and sshd), pinned by digest.
# The script stops the container on every exit, also on a signal: the trap is set before `docker run`.
# The work folder holds the throwaway key of that container and the log of the run. The same trap removes it.
# Variables: GOTESTSUM is the path of gotestsum (default: gotestsum on the path). REAL_SLURM_RUN is the -run pattern (default ^TestRealSlurm$).
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
image=giovtorres/slurm-docker@sha256:2bc007e1e7fcfb99c0913a4d7fa6529dc93183f4989db2305d30ae6d965b6d10
pattern=${REAL_SLURM_RUN:-^TestRealSlurm\$}
gotestsum=${GOTESTSUM:-gotestsum}
name=beehest-slurm-$$
id=
work=
testpid=

if ! command -v docker >/dev/null 2>&1; then
	echo "real-slurm: SKIP docker is not on the path"
	exit 0
fi

if ! timeout 60 docker info >/dev/null 2>&1; then
	echo "real-slurm: the docker daemon does not answer"
	exit 1
fi

# stop ends the test run, removes the container with its volumes and removes the work folder. It runs on every exit.
stop() {
	trap - EXIT
	# make and timeout each send the signal again. A second signal must not end the cleanup.
	trap '' HUP INT TERM
	if [ -n "$testpid" ]; then
		kill "$testpid" 2>/dev/null || true
	fi
	timeout 120 docker rm -f -v "$name" >/dev/null 2>&1 || true
	if [ -n "$id" ]; then
		echo "real-slurm: container removed $id"
	fi
	if [ -n "$work" ]; then
		rm -f "$work/key" "$work/key.pub" "$work/ssh" "$work/known_hosts" "$work/known_hosts.old" "$work/test.log"
		rmdir "$work" && echo "real-slurm: work folder removed $work"
	fi
}
trap stop EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

timeout 900 docker pull -q "$image" >/dev/null

work=$(mktemp -d)
echo "real-slurm: work folder $work"
timeout 30 ssh-keygen -q -t ed25519 -N '' -f "$work/key"

# The ssh wrapper keeps the host key of the container out of the known_hosts file of the user.
printf '#!/bin/sh\nexec ssh -o UserKnownHostsFile=%s/known_hosts "$@"\n' "$work" >"$work/ssh"
chmod 755 "$work/ssh"

id=$(timeout 120 docker run -d --init --privileged --hostname slurmctl --name "$name" --label beehest-real-slurm=1 -p 127.0.0.1::22 "$image")
echo "real-slurm: container started $id"

port=$(timeout 30 docker port "$name" 22/tcp | head -n 1 | sed 's/.*://')
timeout 30 docker exec -i "$name" sh -c 'umask 077; mkdir -p /root/.ssh; cat > /root/.ssh/authorized_keys' <"$work/key.pub"

# sshc runs one command on the head node over ssh, as the adapter does.
sshc() {
	timeout 30 "$work/ssh" -i "$work/key" -p "$port" -o BatchMode=yes -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=5 root@127.0.0.1 "$@"
}

# Ready: every node is idle and slurmdbd answers sacct. The image runs three nodes.
ready=0
n=0
while [ "$n" -lt 60 ]; do
	if [ "$(sshc sinfo -h -o %T 2>/dev/null | sort -u)" = idle ] && sshc sacct -n -X >/dev/null 2>&1; then
		ready=1
		break
	fi
	n=$((n + 1))
	sleep 2
done
if [ "$ready" -ne 1 ]; then
	echo "real-slurm: the cluster was not ready after 120 seconds"
	docker logs --tail 20 "$name" 2>&1 || true
	exit 1
fi

echo "real-slurm: $(sshc sinfo -V)"

log="$work/test.log"
cd "$root"
BEEHEST_REAL_SLURM=1 BEEHEST_REAL_SLURM_PORT="$port" BEEHEST_REAL_SLURM_KEY="$work/key" BEEHEST_REAL_SLURM_SSH="$work/ssh" \
	timeout 900 "$gotestsum" --format standard-verbose -- -count=1 -run "$pattern" ./internal/realtools/ >"$log" 2>&1 &
testpid=$!
rc=0
wait "$testpid" || rc=$?
testpid=
cat "$log"

passed=$(grep -c -- '--- PASS: ' "$log" || true)
echo "real-slurm: $passed tests passed"
if [ "$rc" -eq 0 ] && [ "$passed" -eq 0 ]; then
	echo "real-slurm: the run executed no test"
	exit 1
fi
exit "$rc"
