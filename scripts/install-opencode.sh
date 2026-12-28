#!/bin/sh
# Install the two pinned OpenCode versions, the linux x64 builds (glibc), each checked against the sha256 of its release archive: 1.19.5 into <folder> and 2.6.7 into <folder>/opencode2.
# scripts/install-real-tools.sh calls it, and the real-tools tests that run OpenCode require these versions (cmd/beehest/opencodeenforcer_test.go).
# A pin is the digest that GitHub shows for the asset opencode-linux-x64.tar.gz of the release (`gh release view v<version> -R anomalyco/opencode --json assets`).
# The releases publish no separate checksum file. A new version needs the digest of the new asset, taken from the same command, and a new pin in the test file.
#
# Usage: install-opencode.sh <folder>
set -eu

folder=${1:?usage: install-opencode.sh <folder>}

if [ "$(uname -s)" != Linux ] || { [ "$(uname -m)" != x86_64 ] && [ "$(uname -m)" != amd64 ]; }; then
	echo "install-opencode.sh: the pinned archive is for linux amd64 only" >&2
	exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# install_pinned <version> <sha256 of the archive> <folder>
install_pinned() {
	mkdir -p "$3" "$work/$1"
	archive=$work/$1/opencode.tar.gz
	curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 -m 300 -o "$archive" "https://github.com/anomalyco/opencode/releases/download/v$1/opencode-linux-x64.tar.gz"

	if command -v sha256sum >/dev/null 2>&1; then
		got=$(sha256sum "$archive" | awk '{ print $1 }')
	else
		got=$(shasum -a 256 "$archive" | awk '{ print $1 }')
	fi

	if [ "$got" != "$2" ]; then
		echo "install-opencode.sh: the checksum of opencode-linux-x64.tar.gz $1 does not match the pin" >&2
		exit 1
	fi

	tar -xzf "$archive" -C "$work/$1" opencode
	install -m 0755 "$work/$1/opencode" "$3/opencode"
	"$3/opencode" --version
}

install_pinned 1.19.5 588310a336fa3b9df36b3f0225b26f679d453efaad0cf3d66c3651ef3ec1647a "$folder"
install_pinned 2.6.7 528ca8f31e1260ac12e3a1898227637fec5254fd0286f0b56dbe740b8ba87217 "$folder/opencode2"
