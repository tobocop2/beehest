#!/bin/sh
# Install the pinned Gemini CLI into a folder: version 0.72.0, the release bundle gemini-cli-bundle.zip, checked against its sha256. The bundle needs node 20 or newer.
# scripts/install-real-tools.sh calls it, and the real rows of cmd/beehest/geminireal_test.go read the pin from that file (pinnedGemini).
# The pin is the digest of the asset gemini-cli-bundle.zip of release v0.72.0 (`gh release view v0.72.0 -R google-gemini/gemini-cli --json assets`).
# A new version needs the digest of the new asset, taken from the same command, a new pinnedGemini in the test file, and the recordings of the adapter for that version.
# The folder gets gemini-cli-<version>/ with the bundle and a program named gemini that runs it with the node that is on PATH now.
#
# Usage: install-gemini.sh <folder>
set -eu

folder=${1:?usage: install-gemini.sh <folder>}

version=0.72.0
archive_sha256=f0493ada7715625007e303e43991a035cf7f25fc22d2da39d9e0e1ad383d1454

if ! command -v node >/dev/null 2>&1; then
	echo "install-gemini.sh: node is missing from PATH, and the bundle of gemini needs it" >&2
	exit 1
fi

node_major=$(node --version | sed 's/^v//; s/\..*$//')
if [ "$node_major" -lt 20 ]; then
	echo "install-gemini.sh: gemini needs node 20 or newer, found node $node_major" >&2
	exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$folder"

curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 -m 300 -o "$work/bundle.zip" "https://github.com/google-gemini/gemini-cli/releases/download/v$version/gemini-cli-bundle.zip"

if command -v sha256sum >/dev/null 2>&1; then
	got=$(sha256sum "$work/bundle.zip" | awk '{ print $1 }')
else
	got=$(shasum -a 256 "$work/bundle.zip" | awk '{ print $1 }')
fi

if [ "$got" != "$archive_sha256" ]; then
	echo "install-gemini.sh: the checksum of gemini-cli-bundle.zip $version does not match the pin" >&2
	exit 1
fi

# A new folder for each install keeps files of an older install from mixing with the new bundle: the program of the folder names the newest one.
bundle=$(mktemp -d "$folder/gemini-cli-$version.XXXXXX")

if command -v unzip >/dev/null 2>&1; then
	unzip -q "$work/bundle.zip" -d "$bundle"
else
	python3 -m zipfile -e "$work/bundle.zip" "$bundle"
fi

printf '#!/bin/sh\nexec "%s" "%s/gemini.js" "$@"\n' "$(command -v node)" "$bundle" >"$folder/gemini"
chmod 0755 "$folder/gemini"
"$folder/gemini" --version
