#!/bin/sh
# Print the goreleaser settings for one release channel and tag, as key=value lines for $GITHUB_OUTPUT. Run it in the checkout.
#
#   skip          the value of goreleaser --skip (empty for "all")
#   skip_release  "true" when the GitHub release must not run again
#   latest        "true" when the tag is the newest stable tag, so the image may take the latest tag
#
# Usage: release-channel.sh [channel [tag]]. Channels: all, github, docker, homebrew, aur, snap.
# The snap has its own job in release.yaml, so for "snap" goreleaser publishes nothing.
# A channel other than "all" republishes that channel alone. With no tag, latest is false.
set -eu

channel=${1:-all}
tag=${2:-}

case "$channel" in
all) skip="" skip_release=false ;;
github) skip="docker,homebrew,aur" skip_release=false ;;
docker) skip="homebrew,aur" skip_release=true ;;
homebrew) skip="docker,aur" skip_release=true ;;
aur) skip="docker,homebrew" skip_release=true ;;
snap) skip="docker,homebrew,aur" skip_release=true ;;
*)
	echo "release-channel: unknown channel '$channel'. Use all, github, docker, homebrew, aur or snap." >&2
	exit 1
	;;
esac

# A tag with a hyphen is a prerelease. The newest stable tag is the first one in version order.
newest=$(git tag --list 'v*' --sort=-v:refname | grep -v -- '-' | head -n 1 || true)
latest=false
if [ -n "$tag" ] && [ "$tag" = "$newest" ]; then latest=true; fi

printf 'skip=%s\n' "$skip"
printf 'skip_release=%s\n' "$skip_release"
printf 'latest=%s\n' "$latest"
