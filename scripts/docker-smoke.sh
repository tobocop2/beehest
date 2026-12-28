#!/bin/sh
# Run the image that a goreleaser snapshot loaded into docker, and check that it reports the snapshot version.
# Run it after `goreleaser release --snapshot --clean`. It pushes nothing.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
repo=ghcr.io/tobocop2/beehest

version=$(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' "$root/dist/metadata.json" | head -1)
[ -n "$version" ] || { echo "docker-smoke: no version in dist/metadata.json"; exit 1; }

# A snapshot builds one image for each platform and adds the platform to the tag: <version>-amd64 or <version>-arm64.
# It loads only the platform of the docker server, so the check runs that one.
arch=$(docker version --format '{{.Server.Arch}}')
image="$repo:$version-$arch"
docker image inspect "$image" > /dev/null || { echo "docker-smoke: $image is not loaded"; docker image ls "$repo"; exit 1; }

out=$(docker run --rm "$image" --version)
echo "$out"
case "$out" in
*"$version"*) ;;
*) echo "docker-smoke: --version does not print $version"; exit 1 ;;
esac

docker run --rm --entrypoint test "$image" -s /usr/share/licenses/beehest/THIRD_PARTY_NOTICES || { echo "docker-smoke: the image holds no third-party notices"; exit 1; }

# The list of the Alpine packages names each installed package.
docker run --rm --entrypoint sh "$image" -ec '
	list=/usr/share/licenses/beehest/IMAGE_PACKAGES
	test -s "$list"
	packages=$(apk info 2>/dev/null)
	test -n "$packages"
	for package in $packages; do
		grep -q "^$package " "$list" || { echo "not listed: $package"; exit 1; }
	done
' || { echo "docker-smoke: the image does not list each of its packages"; exit 1; }

# The tools that a workflow runs on the repositories it drives.
docker run --rm --entrypoint git "$image" --version
docker run --rm --entrypoint ssh "$image" -V
docker run --rm --entrypoint id "$image" -u | grep -qv '^0$' || { echo "docker-smoke: the image runs as root"; exit 1; }

# A first run in a repository with "make check": init writes its files and the dry run walks the workflow. No agent is called.
docker run --rm --entrypoint sh "$image" -ec '
	mkdir "$HOME/repo" && cd "$HOME/repo"
	git init -q -b main && git config user.name smoke && git config user.email smoke@example.invalid
	printf "check:\n\t@true\n" > Makefile && echo reports/ > .gitignore
	git add Makefile .gitignore && git commit -qm base
	beehest init --agent claude
	beehest check workflow --dry-run > /tmp/dry || { tail -n 20 /tmp/dry; exit 1; }
' || { echo "docker-smoke: init or the dry run fails in the image"; exit 1; }

# A new start ends the command that a killed beehest left, so the image can prove a recorded process group. The container
# outlives beehest, as with "docker exec".
docker run --rm --init --entrypoint sh "$image" -ec '
	mkdir "$HOME/repo" && cd "$HOME/repo"
	git init -q -b main && git config user.name smoke && git config user.email smoke@example.invalid
	printf "check:\n\t@true\n" > Makefile && echo reports/ > .gitignore
	git add Makefile .gitignore && git commit -qm base
	beehest init --agent claude
	printf "def main(item):\n    command(name = \"hold\", run = [\"sleep\", \"600\"])\n" > hold.star
	beehest item add repo fix-1 --title hold --body-file Makefile
	held() { for d in /proc/[0-9]*; do [ "$(tr "\0" " " 2>/dev/null < "$d/cmdline")" != "sleep 600 " ] || echo "${d#/proc/}"; done; }
	lives() { grep -qs "^State:[[:space:]]*[RSDT]" "/proc/$1/status"; }
	beehest run fix-1 repo --workflow hold.star > /tmp/run 2>&1 &
	run=$!
	n=0
	until old=$(held) && [ -n "$old" ]; do n=$((n + 1)); [ "$n" -lt 60 ] || { cat /tmp/run; exit 1; }; sleep 1; done
	sleep 2
	kill -9 "$run"
	wait "$run" || true
	lives "$old" || { echo "the command ended with beehest, so this checks nothing"; exit 1; }
	beehest run fix-1 repo --workflow hold.star > /tmp/run 2>&1 &
	n=0
	while lives "$old"; do n=$((n + 1)); [ "$n" -lt 60 ] || { echo "the command of the killed run lives"; cat /tmp/run; exit 1; }; sleep 1; done
' || { echo "docker-smoke: a new start leaves the command of a killed run alive"; exit 1; }
echo "docker-smoke: ok $image"
