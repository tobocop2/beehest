#!/bin/sh
# Install the built snap, check the version that it prints, and attach it to the release as beehest_linux_amd64.snap, with its checksum.
# The install changes the machine: run it on a release runner only.
#
# Usage: snap-publish.sh <tag> <file.snap>. It needs sudo, snapd and gh with a token that writes the release.
set -eu

tag=${1:?usage: snap-publish.sh <tag> <file.snap>}
file=${2:?usage: snap-publish.sh <tag> <file.snap>}

# A snap from a file has no store signature, so snapd calls it dangerous.
sudo snap install --dangerous --classic "$file"
out=$(snap run beehest version)
echo "$out"
if [ "$out" != "beehest ${tag#v}" ]; then
	echo "snap-publish: the installed snap does not print beehest ${tag#v}" >&2
	exit 1
fi

cp "$file" beehest_linux_amd64.snap
sha256sum beehest_linux_amd64.snap > beehest_linux_amd64.snap.sha256
gh release upload "$tag" beehest_linux_amd64.snap beehest_linux_amd64.snap.sha256 --clobber
