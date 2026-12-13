#!/bin/sh
# Check that check-flake-tag.sh compares the flake with the newest release tag, and not with the nearest tag.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
script=$here/check-flake-tag.sh
status=0

# The release tags sit on the first commit. A non-release tag sits on the second commit, so it is the nearest tag of HEAD.
repo=$(mktemp -d)
git -C "$repo" init -q
git -C "$repo" -c user.name=test -c user.email=test@example.invalid commit -q --allow-empty -m first
for t in v0.1.0-alpha.5 v0.1.0-alpha.7 v0.1.0-alpha.10; do git -C "$repo" tag "$t"; done
git -C "$repo" -c user.name=test -c user.email=test@example.invalid commit -q --allow-empty -m second
git -C "$repo" tag dogfood-r13-1115
# zz-nightly sorts above every v tag, so a check without the v* filter takes it as the newest tag.
git -C "$repo" tag zz-nightly

mkdir "$repo/docs"

# Write the flake tag, and a docs file that names the same image tag, so a case tests one thing.
flake() {
	printf '      tag = "%s";\n' "$1" > "$repo/flake.nix"
	docs "$1"
}

docs() {
	printf 'docker run --rm ghcr.io/tobocop2/beehest:%s --version\n' "$1" > "$repo/docs/getting-started.md"
}

# expect_docs <name> <ok|refuse> [script arguments]: run the script in the repo with the arguments, flake.nix first when none.
expect_docs() {
	name=$1
	want=$2
	shift 2
	got=0
	(cd "$repo" && sh "$script" "$@") >/dev/null 2>&1 || got=$?
	if [ "$want" = ok ] && [ "$got" -ne 0 ]; then
		echo "FAIL $name: the script refused, want accept"
		status=1
	elif [ "$want" = refuse ] && [ "$got" -eq 0 ]; then
		echo "FAIL $name: the script accepted, want refuse"
		status=1
	else
		echo "ok   $name"
	fi
}

expect() {
	name=$1
	want=$2
	mode=${3:-}
	got=0
	(cd "$repo" && sh "$script" ${mode:+"$mode"} flake.nix) >/dev/null 2>&1 || got=$?
	if [ "$want" = ok ] && [ "$got" -ne 0 ]; then
		echo "FAIL $name: the script refused, want accept"
		status=1
	elif [ "$want" = refuse ] && [ "$got" -eq 0 ]; then
		echo "FAIL $name: the script accepted, want refuse"
		status=1
	else
		echo "ok   $name"
	fi
}

# alpha.10 is the newest by version. By refname alpha.7 sorts after it.
flake 0.1.0-alpha.10
expect "the newest tag" ok
flake 0.1.0-alpha.7
expect "a tag that is not the newest by version" refuse
flake 0.1.0-alpha.5
expect "the oldest tag" refuse
flake 0.1.0-alpha.1
expect "a prefix of the newest tag" refuse
flake dogfood-r13-1115
expect "the nearest tag when it is not a release tag" refuse
flake zz-nightly
expect "a non-release tag that sorts above every release tag" refuse

# A stable tag is newer than a prerelease of the same version.
git -C "$repo" tag v0.1.0
flake 0.1.0
expect "the stable tag after its prereleases" ok
flake 0.1.0-alpha.10
expect "a prerelease after its stable tag" refuse

# Tag push mode: only the exact newest tag passes, so a flake above the newest tag fails.
flake 0.1.0-alpha.11
expect "a flake above the newest tag on a tag push" refuse
flake 0.1.1
expect "a newer stable flake on a tag push" refuse

# Pull request mode: the flake names the newest tag or a version above it.
pr=--pull-request
flake 0.1.0
expect "pull request: the newest tag" ok $pr
flake 0.1.0-alpha.1
expect "pull request: a flake below the newest tag" refuse $pr
flake 0.1.0-alpha.10
expect "pull request: a prerelease below the newest stable tag" refuse $pr
flake 0.1.1-alpha.1
expect "pull request: a prerelease of a later version" ok $pr
flake 0.1.1
expect "pull request: a stable version above the newest tag" ok $pr
flake dogfood-r13-1115
expect "pull request: a flake that is not a version" refuse $pr
printf 'no tag line\n' > "$repo/flake.nix"
expect "pull request: a flake with no tag line" refuse $pr
flake 0.1.0-alpha.1
expect "pull request: a refused flake" refuse $pr
# The check must not leave a ref in the checkout.
if [ -n "$(git -C "$repo" for-each-ref refs/flake-check)" ]; then
	echo "FAIL pull request: the script left a ref in the checkout"
	status=1
else
	echo "ok   pull request: no ref left in the checkout"
fi

# The docker image tag in the docs follows the flake tag, in both modes. The newest tag is v0.1.0 here.
flake 0.1.0
docs 0.1.0-alpha.10
expect_docs "docs: a stale image tag on a tag push" refuse flake.nix
expect_docs "docs: a stale image tag in a pull request" refuse --pull-request flake.nix
printf 'Install\n\nNo image here.\n' > "$repo/docs/getting-started.md"
expect_docs "docs: no image line on a tag push" refuse flake.nix
expect_docs "docs: no image line in a pull request" refuse --pull-request flake.nix
printf 'docker run ghcr.io/tobocop2/beehest:0.1.0 a\ndocker run ghcr.io/tobocop2/beehest:0.1.0-alpha.10 b\n' > "$repo/docs/getting-started.md"
expect_docs "docs: two image lines that differ" refuse flake.nix
printf 'docker run ghcr.io/tobocop2/beehest:0.1.0 a\ndocker run ghcr.io/tobocop2/beehest:0.1.0 b\n' > "$repo/docs/getting-started.md"
expect_docs "docs: two image lines that agree" ok flake.nix
docs 0.1.0
expect_docs "docs: the image tag of the flake" ok flake.nix
expect_docs "docs: the image tag of the flake in a pull request" ok --pull-request flake.nix
expect_docs "docs: a missing docs file" refuse flake.nix nowhere.md
expect_docs "docs: a docs path argument that holds the tag" ok flake.nix docs/getting-started.md
# A stale file at the default path must not matter when the argument names another file.
printf 'docker run ghcr.io/tobocop2/beehest:0.1.0 a\n' > "$repo/other.md"
docs 0.1.0-alpha.10
expect_docs "docs: a docs path argument replaces the default path" ok flake.nix other.md
expect_docs "docs: the default path is read when no docs path is given" refuse flake.nix
# The release commit of the next version in a pull request moves the flake and the docs together.
flake 0.1.1
docs 0.1.0
expect_docs "docs: a release commit that bumps the flake only" refuse --pull-request flake.nix
docs 0.1.1
expect_docs "docs: a release commit that bumps the flake and the docs" ok --pull-request flake.nix
flake 0.1.0

# An underscore is part of a docker image tag, so the check reads it and does not end the tag there.
docs 0.1.0_rc
expect_docs "docs: an image tag with an underscore after the flake tag" refuse flake.nix
docs 0.1.0_
expect_docs "docs: an image tag that ends with an underscore" refuse flake.nix
printf 'docker run ghcr.io/tobocop2/beehest:0.1.0 a\ndocker run ghcr.io/tobocop2/beehest:0.1.0_rc b\n' > "$repo/docs/getting-started.md"
expect_docs "docs: an underscore tag on the second image line" refuse flake.nix
printf 'docker run ghcr.io/tobocop2/beehest:0.1.0_rc a\ndocker run ghcr.io/tobocop2/beehest:0.1.0 b\n' > "$repo/docs/getting-started.md"
expect_docs "docs: an underscore tag on the first image line" refuse flake.nix
printf 'docker run ghcr.io/tobocop2/beehest:0.1.0 a\ndocker run ghcr.io/tobocop2/beehest:_next b\n' > "$repo/docs/getting-started.md"
expect_docs "docs: an image tag that starts with an underscore" refuse flake.nix
# A hyphen can end a tag too. A full stop is left out, because it ends a sentence.
docs 0.1.0-
expect_docs "docs: an image tag that ends with a hyphen" refuse flake.nix
printf 'Run ghcr.io/tobocop2/beehest:0.1.0.\n' > "$repo/docs/getting-started.md"
expect_docs "docs: a full stop after the image tag" ok flake.nix
flake 0.1.1_1
expect_docs "docs: the image tag of a flake tag with an underscore inside" ok --pull-request flake.nix
flake 0.1.0

# A pull request before the next release: the newest tag is a prerelease and the flake names the next one.
git -C "$repo" tag -d v0.1.0 >/dev/null
flake 0.1.0-alpha.11
expect "pull request: the next prerelease before its tag exists" ok $pr
flake 0.1.0-alpha.9
expect "pull request: a prerelease below the newest prerelease" refuse $pr

# The pull request job runs the pull request mode, and the release workflow runs the exact mode.
root=$(dirname "$here")
if grep -v '^[[:space:]]*#' "$root/.github/workflows/flake-check.yaml" | grep -q 'check-flake-tag.sh --pull-request flake.nix'; then
	echo "ok   the pull request job uses the pull request mode"
else
	echo "FAIL the pull request job does not use the pull request mode"
	status=1
fi
if grep -v '^[[:space:]]*#' "$root/.github/workflows/release.yaml" | grep -q 'check-flake-tag.sh flake.nix'; then
	echo "ok   the release workflow uses the exact mode"
else
	echo "FAIL the release workflow does not use the exact mode"
	status=1
fi

# A pull request that changes only the docs line runs the check.
if grep -v '^[[:space:]]*#' "$root/.github/workflows/flake-check.yaml" | grep -q -E '^[[:space:]]*- docs/getting-started\.md[[:space:]]*$'; then
	echo "ok   the pull request job runs when the docs change"
else
	echo "FAIL the pull request job does not run when the docs change"
	status=1
fi

# A checkout with no release tag must fail.
empty=$(mktemp -d)
git -C "$empty" init -q
printf '      tag = "0.1.0";\n' > "$empty/flake.nix"
if (cd "$empty" && sh "$script" flake.nix) >/dev/null 2>&1; then
	echo "FAIL no tag: the script accepted"
	status=1
else
	echo "ok   no release tag"
fi

exit "$status"
