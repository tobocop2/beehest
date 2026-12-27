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
echo "docker-smoke: ok $image"
