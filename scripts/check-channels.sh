#!/bin/sh
# Install a published release from each channel that the release workflow reaches, and check the version that it prints.
# The snap is not here: scripts/snap-publish.sh installs it before the upload.
#
# Usage: check-channels.sh <tag> <channel> <platform>. channel is the channel of the release workflow, platform is
# linux_amd64 or darwin_arm64. It installs into a temporary folder. The cask is the exception: run it on a release runner only.
# A check that fails does not stop the others. The script exits 1 when one failed.
set -eu

tag=${1:?usage: check-channels.sh <tag> <channel> <platform>}
channel=${2:?usage: check-channels.sh <tag> <channel> <platform>}
platform=${3:?usage: check-channels.sh <tag> <channel> <platform>}
version=${tag#v}
release=https://github.com/tobocop2/beehest/releases/download/$tag
dir=$(mktemp -d)
status=0

get() { curl -fsSL --retry 5 --retry-delay 5 --retry-all-errors -o "$2" "$1"; }

# same <output>: the output is the version line of the release.
same() {
	echo "$1"
	[ "$1" = "beehest $version" ]
}

check_archive() {
	archive=beehest_${version}_$platform.tar.gz
	get "$release/checksums.txt" "$dir/checksums.txt"
	get "$release/$archive" "$dir/$archive"
	# An older macOS has shasum and no sha256sum.
	sum=sha256sum
	command -v sha256sum > /dev/null 2>&1 || sum="shasum -a 256"
	(cd "$dir" && grep " $archive\$" checksums.txt | $sum -c -)
	tar -xzf "$dir/$archive" -C "$dir" beehest
	same "$("$dir/beehest" version)"
}

check_installer() {
	get https://tobocop2.github.io/beehest/install.sh "$dir/install.sh"
	BEEHEST_VERSION=$version BEEHEST_INSTALL_DIR="$dir/installed" BEEHEST_NO_MODIFY_PATH=1 sh "$dir/install.sh"
	same "$("$dir/installed/beehest" version)"
}

check_image() {
	same "$(docker run --rm "ghcr.io/tobocop2/beehest:$version" --version)"
}

# The command of the docs. The flake adds the commit of the tag to the version.
check_nix() {
	nix --extra-experimental-features 'nix-command flakes' profile install --profile "$dir/profile" "github:tobocop2/beehest/$tag"
	out=$("$dir/profile/bin/beehest" version)
	echo "$out"
	[ "${out%-???????}" = "beehest $version" ]
}

check_homebrew() {
	brew install --cask tobocop2/tap/beehest
	same "$("$(brew --prefix)/bin/beehest" version)"
}

check_aur() {
	same "$(docker run --rm archlinux:base-devel sh -c 'pacman -Syu --noconfirm --needed git >&2 && useradd -m u && echo "u ALL=(ALL) NOPASSWD: ALL" > /etc/sudoers.d/u && su u -c "git clone https://aur.archlinux.org/beehest-bin.git /tmp/pkg && cd /tmp/pkg && makepkg -si --noconfirm" >&2 && beehest version')"
}

# The channels that a run of the release workflow reaches on this platform. A channel of the workflow needs a line here.
checks="" why=""
case "$channel:$platform" in
all:linux_amd64) checks="archive installer image nix aur" ;;
all:darwin_arm64) checks="archive installer homebrew nix" ;;
github:linux_amd64 | github:darwin_arm64) checks="archive installer nix" ;;
docker:linux_amd64) checks=image ;;
docker:darwin_arm64) why="the image is a Linux image, and the Linux job checks it" ;;
homebrew:darwin_arm64) checks=homebrew ;;
homebrew:linux_amd64) why="the cask is for macOS only" ;;
aur:linux_amd64) checks=aur ;;
aur:darwin_arm64) why="the AUR package is for Linux only" ;;
snap:linux_amd64 | snap:darwin_arm64) why="the snap job installs the snap before the upload" ;;
*)
	echo "check-channels: unknown channel '$channel' or platform '$platform'" >&2
	exit 1
	;;
esac
[ -z "$why" ] || echo "check-channels: no check of $channel on $platform: $why"

for name in $checks; do
	case "$name:$version" in
	aur:*-*)
		echo "check-channels: skip aur: a prerelease is not pushed to the AUR"
		continue
		;;
	esac
	rm -rf "$dir" && mkdir "$dir"
	# A subshell with errexit on: a "set -e" shell turns it off inside a command that is an "if" condition.
	set +e
	(
		set -e
		"check_$name"
	)
	rc=$?
	set -e
	if [ "$rc" -eq 0 ]; then
		echo "check-channels: ok $name $tag"
	else
		echo "check-channels: FAIL $name: $tag did not install and print its version" >&2
		status=1
	fi
done
rm -rf "$dir"
exit $status
