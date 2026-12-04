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

# The tools that a workflow runs on the repositories it drives.
docker run --rm --entrypoint git "$image" --version
docker run --rm --entrypoint ssh "$image" -V
docker run --rm --entrypoint id "$image" -u | grep -qv '^0$' || { echo "docker-smoke: the image runs as root"; exit 1; }
echo "docker-smoke: ok $image"
