#!/bin/sh
# Install the pinned tools of the real-tools suite into a folder (a missing node 22 or npm fails the run): gh 2.101.0 (sha256 checked), dolt and bd through install-contract-tools.sh, claude 2.1.285 and gemini 0.72.0 through npm ci, and opencode 1.19.5 and 2.6.7 through install-opencode.sh.
# `make test-real-tools` runs it. A new gh needs a new sha256: take it from gh_<version>_checksums.txt of the release, and refresh internal/ghcontract/gh-<version>.txt.
# The gh-stack extension is pinned at v0.1.1 and installs only when GH_TOKEN is set, because gh needs the token to fetch an extension. With the token set, a failed extension install fails the run.
#
# Usage: install-real-tools.sh <folder>
set -eu

folder=${1:?usage: install-real-tools.sh <folder>}
here=$(cd "$(dirname "$0")" && pwd)

gh_version=2.101.0
gh_sha256=9bca2d1c16825f109907a23307628a2f0698fbf99662b73a5cf0b020293072b8
claude_version=2.1.285
gemini_version=0.72.0
stack_version=v0.1.1

if [ "$(uname -s)" != Linux ] || { [ "$(uname -m)" != x86_64 ] && [ "$(uname -m)" != amd64 ]; }; then
	echo "install-real-tools.sh: the pinned archives are for linux amd64 only" >&2
	exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$folder"

archive=$work/gh.tar.gz
curl -fsSL --retry 3 --retry-all-errors --retry-delay 2 -o "$archive" "https://github.com/cli/cli/releases/download/v$gh_version/gh_${gh_version}_linux_amd64.tar.gz"

if command -v sha256sum >/dev/null 2>&1; then
	got=$(sha256sum "$archive" | awk '{ print $1 }')
else
	got=$(shasum -a 256 "$archive" | awk '{ print $1 }')
fi

if [ "$got" != "$gh_sha256" ]; then
	echo "install-real-tools.sh: the checksum of gh_${gh_version}_linux_amd64.tar.gz does not match the pin" >&2
	exit 1
fi

tar -xzf "$archive" -C "$work"
install -m 0755 "$work/gh_${gh_version}_linux_amd64/bin/gh" "$folder/gh"

sh "$here/install-contract-tools.sh" "$folder"

# claude installs through npm and needs node 22 or newer. A missing tool is a failure, not a skip.
if ! command -v npm >/dev/null 2>&1 || ! command -v node >/dev/null 2>&1; then
	echo "install-real-tools.sh: node 22 or newer with npm is required for claude, and node or npm is missing from PATH" >&2
	exit 1
fi

node_major=$(node --version | sed 's/^v//; s/\..*$//')
if [ "$node_major" -lt 22 ]; then
	echo "install-real-tools.sh: claude needs node 22 or newer, found node $node_major" >&2
	exit 1
fi

# npm ci reads the integrity hash of claude from the lock file, so the install cannot drift from the pin. Install scripts run, because the one of claude-code puts the native binary in place. The optional @github/keytar and node-pty of Gemini have install scripts too.
npm ci --prefix "$here/real-tools" --no-audit --no-fund
ln -sf "$here/real-tools/node_modules/.bin/claude" "$folder/claude"
ln -sf "$here/real-tools/node_modules/.bin/gemini" "$folder/gemini"

if [ -n "${GH_TOKEN:-}" ]; then
	PATH="$folder:$PATH" gh extension install github/gh-stack --pin "$stack_version"
fi

sh "$here/install-opencode.sh" "$folder"

"$folder/gh" --version
"$folder/claude" --version
"$folder/gemini" --version
echo "claude $claude_version and gemini $gemini_version pinned in scripts/real-tools/package-lock.json"
