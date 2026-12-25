#!/bin/sh
# Fill packaging/snap with the linux amd64 binary of a release, and set the version and the grade of the snap. Run it in the checkout.
#
# Usage: snap-stage.sh <tag>. It needs gh with a token that reads the release.
# A tag with a hyphen is a prerelease: its grade is devel, which the store keeps out of the stable channel.
set -eu

tag=${1:?usage: snap-stage.sh <tag>}
version=${tag#v}
archive=beehest_${version}_linux_amd64.tar.gz
snap=packaging/snap

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

gh release download "$tag" -D "$work" -p "$archive" -p checksums.txt
grep " $archive\$" "$work/checksums.txt" > "$work/sum"
(cd "$work" && sha256sum -c sum)

mkdir -p "$snap/payload"
tar -xzf "$work/$archive" -C "$snap/payload" beehest LICENSE THIRD_PARTY_NOTICES

grade=stable
case "$version" in *-*) grade=devel ;; esac
sed -e "s/^version: .*/version: \"$version\"/" -e "s/^grade: .*/grade: $grade/" "$snap/snapcraft.yaml" > "$work/snapcraft.yaml"
cp "$work/snapcraft.yaml" "$snap/snapcraft.yaml"
