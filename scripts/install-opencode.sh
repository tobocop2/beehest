#!/bin/sh
# Install the pinned OpenCode into a folder: version 1.19.5, the linux x64 build, checked against the sha256 of its binary.
# scripts/install-real-tools.sh calls it, and the real-tools row that runs OpenCode under the sandbox enforcer reads the pin from internal/realtools.
# A new version needs a new sha256: take it from `sha256sum opencode` of the unpacked release, and move pinnedOpenCode in internal/realtools/helpers_test.go with it.
#
# Usage: install-opencode.sh <folder>
set -eu

folder=${1:?usage: install-opencode.sh <folder>}

version=1.19.5
binary_sha256=588310a336fa3b9df36b3f0225b26f679d453efaad0cf3d66c3651ef3ec1647a

if [ "$(uname -s)" != Linux ] || { [ "$(uname -m)" != x86_64 ] && [ "$(uname -m)" != amd64 ]; }; then
	echo "install-opencode.sh: the pinned archive is for linux amd64 only" >&2
	exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$folder"

curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 -m 300 -o "$work/opencode.tar.gz" "https://github.com/anomalyco/opencode/releases/download/v$version/opencode-linux-x64.tar.gz"
tar -xzf "$work/opencode.tar.gz" -C "$work" opencode

if command -v sha256sum >/dev/null 2>&1; then
	got=$(sha256sum "$work/opencode" | awk '{ print $1 }')
else
	got=$(shasum -a 256 "$work/opencode" | awk '{ print $1 }')
fi

if [ "$got" != "$binary_sha256" ]; then
	echo "install-opencode.sh: the checksum of the opencode $version binary does not match the pin" >&2
	exit 1
fi

install -m 0755 "$work/opencode" "$folder/opencode"
"$folder/opencode" --version
