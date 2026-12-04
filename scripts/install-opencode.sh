#!/bin/sh
# Install the pinned OpenCode into a folder: version 1.19.5, the linux x64 build (glibc), checked against the sha256 of the release archive.
# scripts/install-real-tools.sh calls it, and the real-tools row that runs OpenCode under the sandbox enforcer reads the pin from cmd/beehest/opencodeenforcer_test.go.
# The pin is the digest that GitHub shows for the asset opencode-linux-x64.tar.gz of release v1.19.5 (`gh release view v1.19.5 -R anomalyco/opencode --json assets`).
# The release publishes no separate checksum file. A new version needs the digest of the new asset, taken from the same command, and a new pinnedOpenCode in the test file.
#
# Usage: install-opencode.sh <folder>
set -eu

folder=${1:?usage: install-opencode.sh <folder>}

version=1.19.5
archive_sha256=588310a336fa3b9df36b3f0225b26f679d453efaad0cf3d66c3651ef3ec1647a

if [ "$(uname -s)" != Linux ] || { [ "$(uname -m)" != x86_64 ] && [ "$(uname -m)" != amd64 ]; }; then
	echo "install-opencode.sh: the pinned archive is for linux amd64 only" >&2
	exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$folder"

curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 -m 300 -o "$work/opencode.tar.gz" "https://github.com/anomalyco/opencode/releases/download/v$version/opencode-linux-x64.tar.gz"

if command -v sha256sum >/dev/null 2>&1; then
	got=$(sha256sum "$work/opencode.tar.gz" | awk '{ print $1 }')
else
	got=$(shasum -a 256 "$work/opencode.tar.gz" | awk '{ print $1 }')
fi

if [ "$got" != "$archive_sha256" ]; then
	echo "install-opencode.sh: the checksum of opencode-linux-x64.tar.gz $version does not match the pin" >&2
	exit 1
fi

tar -xzf "$work/opencode.tar.gz" -C "$work" opencode
install -m 0755 "$work/opencode" "$folder/opencode"
"$folder/opencode" --version
