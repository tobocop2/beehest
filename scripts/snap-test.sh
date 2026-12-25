#!/bin/sh
# Check snap-stage.sh and snap-publish.sh against fake gh, sudo and snap programs, and check that release.yaml runs both.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(dirname "$here")
status=0
dir=$(mktemp -d)

pass() { echo "ok   $1"; }
fail() {
	echo "FAIL $1"
	status=1
}

# The release of the fake gh: the linux archive of version 1.2.0 and its checksum.
mkdir -p "$dir/release" "$dir/files" "$dir/bin"
printf 'the binary\n' > "$dir/files/beehest"
printf 'MIT\n' > "$dir/files/LICENSE"
printf 'the notices\n' > "$dir/files/THIRD_PARTY_NOTICES"
tar -czf "$dir/release/beehest_1.2.0_linux_amd64.tar.gz" -C "$dir/files" beehest LICENSE THIRD_PARTY_NOTICES
(cd "$dir/release" && sha256sum beehest_1.2.0_linux_amd64.tar.gz > checksums.txt)
cp "$dir/release/beehest_1.2.0_linux_amd64.tar.gz" "$dir/release/beehest_1.3.0-rc.1_linux_amd64.tar.gz"
(cd "$dir/release" && sha256sum beehest_1.3.0-rc.1_linux_amd64.tar.gz >> checksums.txt)

cat > "$dir/bin/gh" <<'EOF'
#!/bin/sh
# release download <tag> -D <folder> -p <name>...   or   release upload <tag> <file> --clobber
echo "gh $*" >> "$FAKE_LOG"
[ "$2" = download ] || exit 0
shift 3
out=.
while [ $# -gt 0 ]; do
	case "$1" in
	-D) out=$2; shift 2 ;;
	-p) cp "$FAKE_RELEASE/$2" "$out/" || exit 1; shift 2 ;;
	*) shift ;;
	esac
done
EOF
cat > "$dir/bin/sudo" <<'EOF'
#!/bin/sh
exec "$@"
EOF
cat > "$dir/bin/snap" <<'EOF'
#!/bin/sh
echo "snap $*" >> "$FAKE_LOG"
[ "$1" = run ] && echo "beehest $FAKE_VERSION"
exit 0
EOF
chmod 755 "$dir/bin/gh" "$dir/bin/sudo" "$dir/bin/snap"
export PATH="$dir/bin:$PATH" FAKE_RELEASE="$dir/release" FAKE_LOG="$dir/log"

checkout() {
	work=$(mktemp -d "$dir/checkout.XXXXXX")
	mkdir -p "$work/packaging/snap"
	cp "$root/packaging/snap/snapcraft.yaml" "$work/packaging/snap/"
}

# stage <tag> <grade>: the payload holds the release binary, the licence and the notices, and the file names the version and the grade.
stage() {
	checkout
	if ! (cd "$work" && sh "$here/snap-stage.sh" "$1") > "$dir/out" 2>&1; then
		fail "stage $1: $(cat "$dir/out")"
		return
	fi
	snap=$work/packaging/snap
	if cmp -s "$snap/payload/beehest" "$dir/files/beehest" && cmp -s "$snap/payload/LICENSE" "$dir/files/LICENSE" &&
		cmp -s "$snap/payload/THIRD_PARTY_NOTICES" "$dir/files/THIRD_PARTY_NOTICES" &&
		grep -qx "version: \"${1#v}\"" "$snap/snapcraft.yaml" && grep -qx "grade: $2" "$snap/snapcraft.yaml"; then
		pass "stage $1"
	else
		fail "stage $1: wrong payload, version or grade"
	fi
}
stage v1.2.0 stable
stage v1.3.0-rc.1 devel

# An archive that does not match checksums.txt is refused, and nothing is staged.
checkout
cp "$dir/release/checksums.txt" "$dir/checksums.good"
printf '%064d  beehest_1.2.0_linux_amd64.tar.gz\n' 0 > "$dir/release/checksums.txt"
if (cd "$work" && sh "$here/snap-stage.sh" v1.2.0) > /dev/null 2>&1; then
	fail "stage: a wrong checksum is accepted"
elif [ -e "$work/packaging/snap/payload/beehest" ]; then
	fail "stage: a wrong checksum leaves a binary in the payload"
else
	pass "stage refuses a wrong checksum"
fi
cp "$dir/checksums.good" "$dir/release/checksums.txt"

# publish <installed version> <want rc>: the upload happens only when the installed snap prints the version of the tag.
publish() {
	: > "$FAKE_LOG"
	folder=$(mktemp -d "$dir/publish.XXXXXX")
	printf 'snap\n' > "$folder/beehest_1.2.0_amd64.snap"
	rc=0
	(cd "$folder" && FAKE_VERSION=$1 sh "$here/snap-publish.sh" v1.2.0 beehest_1.2.0_amd64.snap) > "$dir/out" 2>&1 || rc=$?
	uploads=$(grep -c '^gh release upload v1.2.0 beehest_linux_amd64.snap beehest_linux_amd64.snap.sha256 --clobber$' "$FAKE_LOG" || true)
	installs=$(grep -c '^snap install --dangerous --classic beehest_1.2.0_amd64.snap$' "$FAKE_LOG" || true)
	if [ "$2" = 0 ] && [ "$rc" = 0 ] && [ "$uploads" = 1 ] && [ "$installs" = 1 ]; then
		pass "publish $1"
	elif [ "$2" != 0 ] && [ "$rc" != 0 ] && [ "$uploads" = 0 ] && [ "$installs" = 1 ]; then
		pass "publish refuses $1"
	else
		fail "publish $1: rc=$rc uploads=$uploads installs=$installs: $(cat "$dir/out")"
	fi
}
publish 1.2.0 0
(cd "$folder" && sha256sum -c beehest_linux_amd64.snap.sha256) > /dev/null 2>&1 && pass "the checksum file matches the snap" || fail "publish: no checksum file that matches the snap"
publish 1.2.0-rc.1 1
publish 1.1.0 1

# The release workflow has a snap job that stages, builds and publishes, for the channels "all" and "snap" only.
workflow=$root/.github/workflows/release.yaml
job() { yq -r ".jobs.snap$1" "$workflow"; }
[ "$(job '.needs')" = release ] && pass "the snap job needs the release" || fail "release.yaml: the snap job does not need the release job"
[ "$(job '.if')" = "\${{ !cancelled() && (inputs.channel == 'snap' || (needs.release.result == 'success' && (inputs.channel == '' || inputs.channel == 'all'))) }}" ] && pass "the snap job runs for all and snap" || fail "release.yaml: the snap job has the wrong condition"
# A tag from before the snap does not know the channel, so the release job must not run for it.
[ "$(yq -r '.jobs.release.if' "$workflow")" = "inputs.channel != 'snap'" ] && pass "the release job does not run for snap" || fail "release.yaml: the release job runs for snap"
[ "$(job '.env.GH_TOKEN')" = null ] && pass "the token is not in the env of the whole snap job" || fail "release.yaml: the snap job gives the token to each step"
for run in 'sh scripts/snap-stage.sh "$TAG"' 'sh scripts/snap-publish.sh "$TAG" "$SNAP"'; do
	job '.steps[].run' | grep -Fqx "$run" && pass "release.yaml runs $run" || fail "release.yaml: no step of the snap job runs $run"
done
job '.steps[].uses' | grep -q '^snapcore/action-build@' && pass "release.yaml builds the snap" || fail "release.yaml: the snap job does not build the snap"

exit $status
