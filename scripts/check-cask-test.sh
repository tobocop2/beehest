#!/bin/sh
# Check that check-cask.sh accepts a darwin only cask and refuses a cask with a linux URL, a broken URL or another version.
# It also checks that the docker-image workflow runs check-cask.sh on the cask of its snapshot.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
script=$here/check-cask.sh
workflow=$here/../.github/workflows/docker-image.yaml
status=0
dir=$(mktemp -d)

base='https://github.com/tobocop2/beehest/releases/download/v1.0.0/beehest_#{version}'
darwin=$(printf 'cask "beehest" do\n  version "1.0.0"\n  url "%s_darwin_arm64.tar.gz"\n  url "%s_darwin_amd64.tar.gz"\n  desc "Runs coding agents"\n  homepage "https://github.com/tobocop2/beehest"\n' "$base" "$base")
printf '%s\nend\n' "$darwin" > "$dir/good.rb"
printf '%s\nend\n' "$darwin" | sed 's/desc "Runs coding agents"/desc ""/' > "$dir/nodesc.rb"
printf '%s\nend\n' "$darwin" | sed 's|homepage "https://github.com/tobocop2/beehest"|homepage ""|' > "$dir/nohomepage.rb"
printf '%s\n  url "%s_linux_amd64.tar.gz"\nend\n' "$darwin" "$base" > "$dir/linux.rb"
printf '%s\nend\n' "$darwin" | grep -v 'darwin_arm64' > "$dir/missing.rb"
printf '%s\nend\n' "$darwin" | grep -v 'darwin_arm64' > "$dir/broken.rb"
printf '  url "https://github.com/tobocop2/beehest/releases/download/v1.0.0/beehest_1.0.0_darwin_arm64.tar.gz"\n' >> "$dir/broken.rb"

expect() {
	name=$1
	version=$2
	want=$3
	set +e
	sh "$script" "$dir/$name.rb" "$version" > /dev/null 2>&1
	rc=$?
	set -e
	if [ "$rc" -ne "$want" ]; then
		echo "FAIL $name $version: rc=$rc, want $want"
		status=1
	else
		echo "ok   $name $version"
	fi
}

expect good 1.0.0 0
expect linux 1.0.0 1
expect missing 1.0.0 1
expect broken 1.0.0 1
expect good 2.0.0 1
expect nodesc 1.0.0 1
expect nohomepage 1.0.0 1

# With no version argument, the script reads dist/metadata.json of the current folder, as the CI step does.
mkdir -p "$dir/with-meta/dist" "$dir/no-meta"
printf '{"version":"1.0.0"}\n' > "$dir/with-meta/dist/metadata.json"
expect_in() {
	name=$1
	folder=$2
	want=$3
	set +e
	(cd "$dir/$folder" && sh "$script" "$dir/good.rb" > /dev/null 2>&1)
	rc=$?
	set -e
	if [ "$rc" -ne "$want" ]; then
		echo "FAIL $name: rc=$rc, want $want"
		status=1
	else
		echo "ok   $name"
	fi
}
expect_in "no version, metadata holds 1.0.0" with-meta 0
expect_in "no version, no metadata" no-meta 1

# The workflow runs the check on the cask of the snapshot, and the path filter lists the script. Comments are stripped first.
body=$(grep -v '^ *#' "$workflow")
if ! printf '%s\n' "$body" | grep -Fq 'run: sh scripts/check-cask.sh dist/homebrew/Casks/beehest.rb'; then
	echo "FAIL docker-image.yaml: no step runs scripts/check-cask.sh on dist/homebrew/Casks/beehest.rb"
	status=1
fi
step=$(printf '%s\n' "$body" | awk '/^      - name: Check the cask of the snapshot$/{p=1;print;next} p&&/^      - /{p=0} p{print}')
if ! printf '%s\n' "$step" | grep -Fq 'run: sh scripts/check-cask.sh'; then
	echo "FAIL docker-image.yaml: the step 'Check the cask of the snapshot' is missing or has no check-cask.sh run line"
	status=1
fi
if printf '%s\n' "$step" | grep -Eq '^ +(if|continue-on-error):'; then
	echo "FAIL docker-image.yaml: the step 'Check the cask of the snapshot' has an if or continue-on-error line"
	status=1
fi
if ! printf '%s\n' "$body" | grep -Fq -- '- scripts/check-cask.sh'; then
	echo "FAIL docker-image.yaml: the paths filter does not list scripts/check-cask.sh"
	status=1
fi

exit $status
