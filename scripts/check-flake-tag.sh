#!/bin/sh
# Fail when the tag string in flake.nix is behind the release tags of the repository. Run it in a checkout that holds all tags.
#
# Usage: check-flake-tag.sh [--pull-request] [flake.nix]
# A release tag starts with "v". Other tags are ignored. The newest tag is the first one in version order, and a stable tag
# sorts after the prereleases of the same version.
# Without a flag the flake must name the newest tag exactly. This is the rule for a tag push.
# With --pull-request the flake must name the newest tag or a version above it. The tag of the next release does not exist yet.
set -eu

mode=exact
if [ "${1:-}" = "--pull-request" ]; then
	mode=pull-request
	shift
fi
flake=${1:-flake.nix}

order() {
	git -c versionsort.suffix=- for-each-ref --sort=-version:refname:lstrip=2 --format='%(refname:lstrip=2)' "$@"
}

latest=$(order 'refs/tags/v*' | head -n 1)
if [ -z "$latest" ]; then
	echo "check-flake-tag: the checkout has no release tag. Fetch the tags first." >&2
	exit 1
fi

echo "newest release tag: ${latest}"
if grep -F -q "tag = \"${latest#v}\";" "$flake"; then
	exit 0
fi
if [ "$mode" = exact ]; then
	echo "check-flake-tag: $flake does not name ${latest#v} in its tag line. Set tag = \"${latest#v}\"; in $flake." >&2
	exit 1
fi

named=$(sed -n 's/^.*tag = "\([0-9][^"]*\)";.*$/\1/p' "$flake" | head -n 1)
if [ -z "$named" ]; then
	echo "check-flake-tag: $flake has no tag line with a version. Set tag = \"${latest#v}\"; in $flake." >&2
	exit 1
fi
# Put the flake version in the same ref sort as the release tags, so that git orders both. The ref goes away when the script ends.
candidate="refs/flake-check/v${named}"
trap 'git update-ref -d "$candidate"' EXIT
git update-ref "$candidate" HEAD
top=$(order 'refs/tags/v*' 'refs/flake-check/v*' | head -n 1)
if [ "$top" != "v${named}" ]; then
	echo "check-flake-tag: $flake names ${named}, which is below the newest release tag ${latest#v}. Set tag = \"${latest#v}\"; in $flake." >&2
	exit 1
fi
