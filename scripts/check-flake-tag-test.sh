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

flake() {
	printf '      tag = "%s";\n' "$1" > "$repo/flake.nix"
}

expect() {
	name=$1
	want=$2
	got=0
	(cd "$repo" && sh "$script" flake.nix) >/dev/null 2>&1 || got=$?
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
