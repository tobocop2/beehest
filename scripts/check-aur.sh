#!/bin/sh
# Check the PKGBUILD that a goreleaser snapshot wrote for the AUR package beehest-bin.
#
# Usage: check-aur.sh [pkgbuild] [dist]. The defaults are dist/aur/beehest-bin.pkgbuild and dist, relative to the current folder.
#
# The PKGBUILD must name the package beehest-bin and the snapshot version (the AUR forbids a hyphen in pkgver, so goreleaser writes an underscore).
# For each linux architecture it must name the GitHub release URL of the archive and the sha256 that dist/checksums.txt holds for that archive.
# It must install the LICENSE and THIRD_PARTY_NOTICES, and name no darwin archive.
set -eu

dist=${2:-dist}
pkgbuild=${1:-$dist/aur/beehest-bin.pkgbuild}
status=0

fail() {
	echo "check-aur: $1"
	status=1
}

[ -f "$pkgbuild" ] || { echo "check-aur: no PKGBUILD at $pkgbuild"; exit 1; }
version=$(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' "$dist/metadata.json" | head -n 1)
tag=$(sed -n 's/.*"tag": *"\([^"]*\)".*/\1/p' "$dist/metadata.json" | head -n 1)
[ -n "$version" ] && [ -n "$tag" ] || { echo "check-aur: no version or tag in $dist/metadata.json"; exit 1; }

grep -Fxq "pkgname='beehest-bin'" "$pkgbuild" || fail "the package name is not beehest-bin"

pkgver=$(printf '%s' "$version" | tr - _)
grep -Fxq "pkgver=$pkgver" "$pkgbuild" || fail "no pkgver=$pkgver line"

for pair in aarch64:arm64 x86_64:amd64; do
	arch=${pair%%:*}
	goarch=${pair#*:}
	archive=beehest_${version}_linux_$goarch.tar.gz
	sum=$(awk -v f="$archive" '$2 == f {print $1}' "$dist/checksums.txt")
	[ -n "$sum" ] || { fail "$dist/checksums.txt has no line for $archive"; continue; }
	url=https://github.com/tobocop2/beehest/releases/download/$tag/$archive
	# The URL is compared as text, not as a pattern: it holds the tag and the version, where "." and "+" are plain characters.
	sed -n "s/^source_$arch=(\"[^\"]*::\(.*\)\")\$/\1/p" "$pkgbuild" | grep -Fxq -- "$url" || fail "no source_$arch line for $url"
	grep -Fxq "sha256sums_$arch=('$sum')" "$pkgbuild" || fail "no sha256sums_$arch line with $sum"
done

grep -Eq '^  install -Dm644 "\./LICENSE" "\$\{pkgdir\}/usr/share/licenses/\$\{pkgname\}/LICENSE"$' "$pkgbuild" || fail "package() does not install the LICENSE"
grep -Eq '^  install -Dm644 "\./THIRD_PARTY_NOTICES" "\$\{pkgdir\}/usr/share/licenses/\$\{pkgname\}/THIRD_PARTY_NOTICES"$' "$pkgbuild" || fail "package() does not install THIRD_PARTY_NOTICES"

if grep -qi 'darwin' "$pkgbuild"; then
	fail "the PKGBUILD names darwin: $(grep -i darwin "$pkgbuild" | head -n 1)"
fi

[ "$status" -eq 0 ] && echo "check-aur: ok $pkgbuild"
exit $status
