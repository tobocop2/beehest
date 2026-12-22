#!/bin/sh
# Check that check-aur.sh accepts the PKGBUILD of a snapshot and refuses a PKGBUILD with a wrong name, version, URL, checksum or license line.
# It also checks that the release-snapshot job of ci.yaml runs check-aur.sh after it builds the snapshot.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
script=$here/check-aur.sh
workflow=$here/../.github/workflows/ci.yaml
status=0
dir=$(mktemp -d)

ver=1.0.0-SNAPSHOT-abc
tag=v0.9.0
amd=beehest_${ver}_linux_amd64.tar.gz
arm=beehest_${ver}_linux_arm64.tar.gz
sum_amd=$(printf 'amd' | sha256sum | cut -d' ' -f1)
sum_arm=$(printf 'arm' | sha256sum | cut -d' ' -f1)
base=https://github.com/tobocop2/beehest/releases/download/$tag

# make_dist <folder> writes a snapshot dist folder with a good PKGBUILD in it.
make_dist() {
	mkdir -p "$1/aur"
	printf '{"project_name":"beehest","tag":"%s","version":"%s"}\n' "$tag" "$ver" > "$1/metadata.json"
	printf '%s  beehest_%s_darwin_arm64.tar.gz\n%s  %s\n%s  %s\n' "$(printf 'dar' | sha256sum | cut -d' ' -f1)" "$ver" "$sum_amd" "$amd" "$sum_arm" "$arm" > "$1/checksums.txt"
	cat > "$1/aur/beehest-bin.pkgbuild" <<EOF
pkgname='beehest-bin'
pkgver=1.0.0_SNAPSHOT_abc
pkgrel=1
license=('MIT')

source_aarch64=("\${pkgname}_\${pkgver}_aarch64.tar.gz::$base/$arm")
sha256sums_aarch64=('$sum_arm')

source_x86_64=("\${pkgname}_\${pkgver}_x86_64.tar.gz::$base/$amd")
sha256sums_x86_64=('$sum_amd')

package() {
  install -Dm755 "./beehest" "\${pkgdir}/usr/bin/beehest"
  install -Dm644 "./LICENSE" "\${pkgdir}/usr/share/licenses/\${pkgname}/LICENSE"
}
EOF
}

# expect <name> <want rc> <sed script for the PKGBUILD> <sed script for checksums.txt> <text the output must hold>
expect() {
	name=$1
	want=$2
	make_dist "$dir/$name"
	[ -z "$3" ] || { sed "$3" "$dir/$name/aur/beehest-bin.pkgbuild" > "$dir/$name/edited" && mv "$dir/$name/edited" "$dir/$name/aur/beehest-bin.pkgbuild"; }
	[ -z "$4" ] || { sed "$4" "$dir/$name/checksums.txt" > "$dir/$name/edited" && mv "$dir/$name/edited" "$dir/$name/checksums.txt"; }
	set +e
	sh "$script" "$dir/$name/aur/beehest-bin.pkgbuild" "$dir/$name" > "$dir/$name.out" 2>&1
	rc=$?
	set -e
	if [ "$rc" -ne "$want" ] || ! grep -Fq -- "$5" "$dir/$name.out"; then
		echo "FAIL $name: rc=$rc, want $want, output must hold '$5'"
		cat "$dir/$name.out"
		status=1
	else
		echo "ok   $name"
	fi
}

expect good 0 '' '' 'check-aur: ok'
expect wrong-name 1 "s/^pkgname='beehest-bin'/pkgname='beehest'/" '' 'not beehest-bin'
expect wrong-version 1 's/^pkgver=.*/pkgver=1.0.1/' '' 'no pkgver=1.0.0_SNAPSHOT_abc'
expect hyphen-version 1 's/^pkgver=.*/pkgver=1.0.0-SNAPSHOT-abc/' '' 'no pkgver=1.0.0_SNAPSHOT_abc'
expect wrong-tag 1 "s|download/$tag/|download/v0.8.0/|" '' 'no source_aarch64 line'
expect tag-dots-changed 1 "s|download/$tag/|download/v0x9x0/|" '' 'no source_aarch64 line'
expect wrong-archive 1 "s|$amd|beehest_${ver}_linux_amd64.zip|" '' 'no source_x86_64 line'
expect wrong-x86-sum 1 "s|^sha256sums_x86_64=.*|sha256sums_x86_64=('$sum_arm')|" '' 'no sha256sums_x86_64 line'
expect wrong-arm-sum 1 "s|^sha256sums_aarch64=.*|sha256sums_aarch64=('$sum_amd')|" '' 'no sha256sums_aarch64 line'
expect checksums-lack-arm 1 '' "/linux_arm64/d" 'has no line for'
expect no-license 1 '/LICENSE/d' '' 'does not install the LICENSE'
expect darwin-source 1 's|linux_amd64|darwin_amd64|' '' 'names darwin'

# A missing PKGBUILD is an error, not a pass.
make_dist "$dir/missing"
set +e
sh "$script" "$dir/missing/aur/nothing.pkgbuild" "$dir/missing" > /dev/null 2>&1
rc=$?
set -e
if [ "$rc" -ne 1 ]; then
	echo "FAIL missing PKGBUILD: rc=$rc, want 1"
	status=1
else
	echo "ok   missing PKGBUILD"
fi

# The release-snapshot job runs the check on the PKGBUILD of the snapshot, after the step that builds it.
if ! command -v yq > /dev/null 2>&1; then
	echo "FAIL yq is not installed: the test reads the YAML of ci.yaml with it"
	exit 1
fi
steps=$(yq -r '.jobs["release-snapshot"].steps[] | .name // .uses' "$workflow" | tr '\n' '|')
case $steps in
	*'|Build the release snapshot|Check the AUR package of the snapshot|'* | *'|Build the release snapshot|Check the AUR package of the snapshot') echo "ok   the snapshot job checks the AUR package after the build" ;;
	*)
		echo "FAIL ci.yaml: the release-snapshot job has no step 'Check the AUR package of the snapshot' after 'Build the release snapshot': $steps"
		status=1
		;;
esac
run=$(yq -r '.jobs["release-snapshot"].steps[] | select(.name == "Check the AUR package of the snapshot") | .run' "$workflow")
if [ "$run" != 'sh scripts/check-aur.sh' ]; then
	echo "FAIL ci.yaml: the step 'Check the AUR package of the snapshot' runs '$run', want 'sh scripts/check-aur.sh'"
	status=1
fi
# A != null test sees a key whose value is false; the // operator reads false as missing, so it would pass "if: false".
if [ "$(yq -r '.jobs["release-snapshot"].steps[] | select(.name == "Check the AUR package of the snapshot") | (.["continue-on-error"] != null) or (.["if"] != null)' "$workflow")" != false ]; then
	echo "FAIL ci.yaml: the step 'Check the AUR package of the snapshot' has an if or continue-on-error line"
	status=1
fi

exit $status
