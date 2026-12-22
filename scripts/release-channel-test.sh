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
expect github v0.10.0 "skip=docker,homebrew,aur skip_release=false latest=true "
expect docker v0.10.0 "skip=homebrew,aur skip_release=true latest=true "
expect homebrew v0.10.0 "skip=docker,aur skip_release=true latest=true "
expect aur v0.10.0 "skip=docker,homebrew skip_release=true latest=true "
# An older stable tag and a prerelease tag never take latest. v0.9.0 is older than v0.10.0 by version only.
expect docker v0.1.0 "skip=homebrew,aur skip_release=true latest=false "
expect docker v0.9.0 "skip=homebrew,aur skip_release=true latest=false "
expect all v0.11.0-rc.1 "skip= skip_release=false latest=false "

# A channel that does not exist must fail, must print nothing on stdout, and must say which channels exist.
want_err="release-channel: unknown channel 'scoop'. Use all, github, docker, homebrew or aur."
if out=$(cd "$repo" && sh "$script" scoop 2>"$repo/err"); then
	echo "FAIL scoop: the script accepted an unknown channel"
	status=1
elif [ -n "$out" ]; then
	echo "FAIL scoop: the script printed '$out' for an unknown channel"
	status=1
elif [ "$(cat "$repo/err")" != "$want_err" ]; then
	echo "FAIL scoop: the error is '$(cat "$repo/err")', want '$want_err'"
	status=1
else
	echo "ok   scoop refused"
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
if ! command -v yq > /dev/null 2>&1; then
	echo "FAIL yq is not installed: the test reads the YAML of the workflow and of .goreleaser.yaml with it"
	exit 1
fi
# The step that runs goreleaser must hold the key in its own env. A key on another step never reaches goreleaser.
publish_key=$(yq -r '.jobs.release.steps[] | select(.name == "Publish the release") | .env.AUR_SSH_KEY' "$workflow")
if [ "$publish_key" != '${{ secrets.AUR_SSH_KEY }}' ]; then
	echo "FAIL release.yaml: the step 'Publish the release' has env AUR_SSH_KEY '$publish_key', want '\${{ secrets.AUR_SSH_KEY }}'"
	status=1
else
	echo "ok   the publish step reads AUR_SSH_KEY"
fi
for entry in 'options: [all, github, docker, homebrew, aur]'; do
	if ! printf '%s\n' "$body" | grep -Fq "$entry"; then
		echo "FAIL release.yaml: missing entry $entry"
		status=1
	fi
done
for entry in 'SKIP: ${{ steps.channel.outputs.skip }}' 'BEEHEST_SKIP_RELEASE: ${{ steps.channel.outputs.skip_release }}' 'BEEHEST_LATEST: ${{ steps.channel.outputs.latest }}'; do
	if ! printf '%s\n' "$body" | grep -Fq "$entry"; then
		echo "FAIL release.yaml: missing env entry $entry"
		status=1
	fi
done

# The aurs stanza must read the key from AUR_SSH_KEY and must not push a prerelease.
goreleaser_yaml=$here/../.goreleaser.yaml
# Control: yq reads this file at all. A broken yq prints an empty value for each key below, and that would read as a failure of the stanza.
if [ "$(yq -r '.project_name' "$goreleaser_yaml")" != beehest ]; then
	echo "FAIL .goreleaser.yaml: yq cannot read project_name"
	exit 1
fi
for key in private_key skip_upload git_url; do
	want='{{ .Env.AUR_SSH_KEY }}'
	[ "$key" = skip_upload ] && want=auto
	[ "$key" = git_url ] && want=ssh://aur@aur.archlinux.org/beehest-bin.git
	got=$(yq -r ".aurs[] | select(.name == \"beehest-bin\") | .$key" "$goreleaser_yaml")
	if [ "$got" != "$want" ]; then
		echo "FAIL .goreleaser.yaml: the aurs stanza has $key '$got', want '$want'"
		status=1
	else
		echo "ok   aurs has $key: $want"
	fi
done

# The CI workflows must run the tests of the two check scripts. A workflow that drops the step leaves every script test green.
# A != null test sees a key whose value is false, where the // operator reads false as missing.
ci_workflow=$here/../.github/workflows/ci.yaml
image_workflow=$here/../.github/workflows/docker-image.yaml
for entry in "$ci_workflow|release-snapshot|Test the AUR check|sh scripts/check-aur-test.sh" "$image_workflow|image|Test the cask check|sh scripts/check-cask-test.sh"; do
	file=${entry%%|*}
	rest=${entry#*|}
	job=${rest%%|*}
	rest=${rest#*|}
	name=${rest%%|*}
	want=${rest#*|}
	step=".jobs[\"$job\"].steps[] | select(.name == \"$name\")"
	got=$(yq -r "$step | .run" "$file")
	if [ "$got" != "$want" ]; then
		echo "FAIL $(basename "$file"): the step '$name' runs '$got', want '$want'"
		status=1
	elif [ "$(yq -r "$step | (.[\"continue-on-error\"] != null) or (.[\"if\"] != null)" "$file")" != false ]; then
		echo "FAIL $(basename "$file"): the step '$name' has an if or continue-on-error line"
		status=1
	else
		echo "ok   $(basename "$file") runs '$want'"
	fi
done

# The check above runs from docker-image.yaml, so a pull request that edits only ci.yaml must start that workflow.
# The read is structural: a line under push.paths or paths-ignore does not start the workflow for a pull request.
# The on key is read as a string by yq v4 and as a boolean (key "true") by the older jq-based yq, so the query tries both.
if ! yq -r '(.on // .["true"]).pull_request.paths[]' "$image_workflow" | grep -Fxq '.github/workflows/ci.yaml'; then
	echo "FAIL docker-image.yaml: the paths filter does not list .github/workflows/ci.yaml"
	status=1
else
	echo "ok   docker-image.yaml runs on a change to ci.yaml"
fi

exit $status
