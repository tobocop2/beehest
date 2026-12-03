#!/bin/sh
# Check that release-channel.sh maps each channel to the settings the release workflow passes to goreleaser,
# and that release.yaml passes each of them on.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
script=$here/release-channel.sh
workflow=$here/../.github/workflows/release.yaml
status=0

# A repository with these tags. The newest stable tag is v0.10.0: by refname it sorts before v0.9.0, by version it sorts after.
repo=$(mktemp -d)
git -C "$repo" init -q
git -C "$repo" -c user.name=test -c user.email=test@example.invalid commit -q --allow-empty -m start
for t in v0.1.0 v0.2.0 v0.9.0 v0.10.0 v0.11.0-rc.1; do git -C "$repo" tag "$t"; done

expect() {
	channel=$1
	tag=$2
	want=$3
	got=$(cd "$repo" && sh "$script" "$channel" $tag | tr '\n' ' ')
	if [ "$got" != "$want" ]; then
		echo "FAIL $channel $tag: got '$got', want '$want'"
		status=1
	else
		echo "ok   $channel $tag"
	fi
}

expect all "" "skip= skip_release=false latest=false "
expect github v0.10.0 "skip=docker,homebrew skip_release=false latest=true "
expect docker v0.10.0 "skip=homebrew skip_release=true latest=true "
expect homebrew v0.10.0 "skip=docker skip_release=true latest=true "
# An older stable tag and a prerelease tag never take latest. v0.9.0 is older than v0.10.0 by version only.
expect docker v0.1.0 "skip=homebrew skip_release=true latest=false "
expect docker v0.9.0 "skip=homebrew skip_release=true latest=false "
expect all v0.11.0-rc.1 "skip= skip_release=false latest=false "

# A channel that does not exist must fail, and must print nothing on stdout.
if out=$(cd "$repo" && sh "$script" aur 2>/dev/null); then
	echo "FAIL aur: the script accepted an unknown channel"
	status=1
elif [ -n "$out" ]; then
	echo "FAIL aur: the script printed '$out' for an unknown channel"
	status=1
else
	echo "ok   aur refused"
fi

# The release workflow must pass each setting of the script to goreleaser. The keys come from the script, so a renamed key fails here.
# Comments are stripped first, so a flag that survives only in a comment does not count.
body=$(grep -v '^ *#' "$workflow")
if ! printf '%s\n' "$body" | grep -q '^        id: channel$'; then
	echo "FAIL release.yaml: the step that runs the channel script has no id 'channel'"
	status=1
fi
# The channel step must pass the channel and the tag to the script, and its env must set both.
call=$(printf '%s\n' "$body" | grep -F 'scripts/release-channel.sh' || true)
if ! printf '%s\n' "$call" | grep -Fq '"${CHANNEL:-all}"' || ! printf '%s\n' "$call" | grep -Fq '"$TAG"'; then
	echo "FAIL release.yaml: the channel step does not pass \"\${CHANNEL:-all}\" and \"\$TAG\" to scripts/release-channel.sh"
	status=1
fi
for entry in 'CHANNEL: ${{ inputs.channel }}' 'TAG: ${{ inputs.tag || github.ref_name }}'; do
	if ! printf '%s\n' "$body" | grep -Fq "$entry"; then
		echo "FAIL release.yaml: missing env entry $entry"
		status=1
	fi
done
for key in $(cd "$repo" && sh "$script" all | cut -d= -f1); do
	if ! printf '%s\n' "$body" | grep -Eq "^ +[A-Z_]+: \\$\\{\\{ steps\\.channel\\.outputs\\.$key \\}\\}\$"; then
		echo "FAIL release.yaml: no env entry reads steps.channel.outputs.$key"
		status=1
	else
		echo "ok   release.yaml reads $key"
	fi
done

# The run block that publishes must read SKIP and pass it as --skip, and the env must name the variables that block and goreleaser.yaml read.
run=$(awk '/- name: Publish the release/{p=1} p&&/^ +run: \|/{r=1;next} p&&/^ +env:/{r=0} r{sub(/^ *#.*/,""); sub(/ #.*$/,""); print}' "$workflow")
if ! printf '%s\n' "$run" | grep -Fq 'if [ -n "$SKIP" ]' || ! printf '%s\n' "$run" | grep -Fq 'goreleaser release --clean --skip="$SKIP"'; then
	echo "FAIL release.yaml: the publish run block does not pass --skip=\"\$SKIP\" to goreleaser"
	status=1
fi
for entry in 'SKIP: ${{ steps.channel.outputs.skip }}' 'BEEHEST_SKIP_RELEASE: ${{ steps.channel.outputs.skip_release }}' 'BEEHEST_LATEST: ${{ steps.channel.outputs.latest }}'; do
	if ! printf '%s\n' "$body" | grep -Fq "$entry"; then
		echo "FAIL release.yaml: missing env entry $entry"
		status=1
	fi
done

exit $status
