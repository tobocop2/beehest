#!/bin/sh
# Fail when the tag string in flake.nix is not the newest release tag of the repository. Run it in a checkout that holds all tags.
#
# Usage: check-flake-tag.sh [flake.nix]
# A release tag starts with "v". Other tags are ignored. The newest tag is the first one in version order, and a stable tag
# sorts after the prereleases of the same version.
set -eu

flake=${1:-flake.nix}

latest=$(git -c versionsort.suffix=- tag --list 'v*' --sort=-v:refname | head -n 1)
if [ -z "$latest" ]; then
	echo "check-flake-tag: the checkout has no release tag. Fetch the tags first." >&2
	exit 1
fi

echo "newest release tag: ${latest}"
if ! grep -F -q "tag = \"${latest#v}\";" "$flake"; then
	echo "check-flake-tag: $flake does not name ${latest#v} in its tag line. Set tag = \"${latest#v}\"; in $flake." >&2
	exit 1
fi
