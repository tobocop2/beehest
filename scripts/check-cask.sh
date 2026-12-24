#!/bin/sh
# Check the Homebrew cask that a goreleaser snapshot wrote. The cask is macOS only.
#
# Usage: check-cask.sh <cask.rb> [version]. Without a version, it reads dist/metadata.json of the snapshot, relative to the current folder.
#
# The cask must hold the version stanza, a description, the repository as its homepage, and exactly two download URLs: the darwin arm64 and darwin amd64 archives of the GitHub release,
# named beehest_#{version}_darwin_<arch>.tar.gz (Ruby fills in the version stanza). It must hold no linux URL.
set -eu

cask=${1:?usage: check-cask.sh <cask.rb> [version]}
version=${2:-$(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' dist/metadata.json | head -n 1)}
[ -n "$version" ] || { echo "check-cask: no version argument and no version in dist/metadata.json"; exit 1; }
status=0

fail() {
	echo "check-cask: $1"
	status=1
}

grep -Fq "version \"$version\"" "$cask" || fail "no version stanza \"$version\""

grep -Eq '^ *desc "[^"]+"' "$cask" || fail "no description"
grep -Fq 'homepage "https://github.com/tobocop2/beehest"' "$cask" || fail "the homepage is not the repository"

urls=$(grep -E '^ *url ' "$cask" || true)
count=$(printf '%s\n' "$urls" | grep -c . || true)
[ "$count" -eq 2 ] || fail "expected 2 url lines, found $count"

for arch in arm64 amd64; do
	printf '%s\n' "$urls" | grep -Eq "\"https://github\.com/tobocop2/beehest/releases/download/[^/\"]+/beehest_#\{version\}_darwin_$arch\.tar\.gz\"" || fail "no darwin $arch url on the GitHub release"
done

if grep -qi 'linux' "$cask"; then
	fail "the cask names linux: $(grep -i linux "$cask" | head -n 1)"
fi

[ "$status" -eq 0 ] && echo "check-cask: ok $cask"
exit $status
