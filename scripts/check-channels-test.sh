#!/bin/sh
# Check check-channels.sh against fake curl, docker, nix and brew programs, and check that release.yaml runs it.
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

# The fake programs "install" a beehest that prints FAKE_VERSION.
mkdir -p "$dir/bin" "$dir/files"
cat > "$dir/bin/curl" <<'EOF'
#!/bin/sh
# curl <flags> -o <file> <url>
while [ $# -gt 0 ]; do
	case "$1" in
	-o) out=$2; shift 2 ;;
	https://*) url=$1; shift ;;
	*) shift ;;
	esac
done
echo "curl $url" >> "$FAKE_LOG"
case "$url" in
*/install.sh) printf 'mkdir -p "$BEEHEST_INSTALL_DIR" && cp "%s" "$BEEHEST_INSTALL_DIR/beehest"\n' "$FAKE_FILES/beehest" > "$out" ;;
*) cp "$FAKE_FILES/${url##*/}" "$out" ;;
esac
EOF
cat > "$dir/bin/docker" <<'EOF'
#!/bin/sh
echo "docker $*" >> "$FAKE_LOG"
echo "beehest $FAKE_VERSION"
EOF
cat > "$dir/bin/nix" <<'EOF'
#!/bin/sh
echo "nix $*" >> "$FAKE_LOG"
while [ $# -gt 0 ]; do
	if [ "$1" = --profile ]; then
		mkdir -p "$2/bin" && printf '#!/bin/sh\necho "beehest %s-abc1234"\n' "$FAKE_VERSION" > "$2/bin/beehest" && chmod 755 "$2/bin/beehest"
	fi
	shift
done
EOF
cat > "$dir/bin/brew" <<'EOF'
#!/bin/sh
echo "brew $*" >> "$FAKE_LOG"
[ "$1" != --prefix ] || echo "$FAKE_PREFIX"
EOF
chmod 755 "$dir/bin/curl" "$dir/bin/docker" "$dir/bin/nix" "$dir/bin/brew"
export PATH="$dir/bin:$PATH" FAKE_FILES="$dir/files" FAKE_LOG="$dir/log" FAKE_PREFIX="$dir/prefix"

printf '#!/bin/sh\necho "beehest $FAKE_VERSION"\n' > "$dir/files/beehest"
chmod 755 "$dir/files/beehest"
mkdir -p "$dir/prefix/bin"
cp "$dir/files/beehest" "$dir/prefix/bin/beehest"
for platform in linux_amd64 darwin_arm64; do
	tar -czf "$dir/files/beehest_1.2.0_$platform.tar.gz" -C "$dir/files" beehest
done
(cd "$dir/files" && sha256sum beehest_1.2.0_*.tar.gz > checksums.txt)

# run <installed version> <tag> <channel> <platform>: sets rc, and checked to the channels that the output names as ok.
run() {
	: > "$FAKE_LOG"
	rc=0
	FAKE_VERSION=$1 sh "$here/check-channels.sh" "$2" "$3" "$4" > "$dir/out" 2>&1 || rc=$?
	checked=$(sed -n 's/^check-channels: ok \([a-z]*\) .*/\1/p' "$dir/out" | tr '\n' ' ')
}

# expect <name> <version> <tag> <channel> <platform> <ok|fail> <channels checked>
expect() {
	run "$2" "$3" "$4" "$5"
	got=ok
	[ "$rc" = 0 ] || got=fail
	if [ "$got" = "$6" ] && [ "$checked" = "$7" ]; then
		pass "$1"
	else
		fail "$1: $got, checked '$checked'; want $6, '$7': $(cat "$dir/out")"
	fi
}

expect "all on linux, a prerelease-free tag" 1.2.0 v1.2.0 all linux_amd64 ok "archive installer image nix aur "
expect "all on macOS" 1.2.0 v1.2.0 all darwin_arm64 ok "archive installer homebrew nix "
expect "github alone" 1.2.0 v1.2.0 github linux_amd64 ok "archive installer nix "
expect "github alone on macOS" 1.2.0 v1.2.0 github darwin_arm64 ok "archive installer nix "
expect "docker alone" 1.2.0 v1.2.0 docker linux_amd64 ok "image "
expect "homebrew alone" 1.2.0 v1.2.0 homebrew darwin_arm64 ok "homebrew "
expect "aur alone" 1.2.0 v1.2.0 aur linux_amd64 ok "aur "
# A pair with nothing to check says why. An unknown channel or platform fails.
for pair in homebrew:linux_amd64 docker:darwin_arm64 aur:darwin_arm64 snap:linux_amd64 snap:darwin_arm64; do
	expect "no check for $pair" 1.2.0 v1.2.0 "${pair%:*}" "${pair#*:}" ok ""
	grep -q "^check-channels: no check of ${pair%:*} on ${pair#*:}: ." "$dir/out" && pass "$pair says why" || fail "$pair says nothing: $(cat "$dir/out")"
done
expect "an unknown channel" 1.2.0 v1.2.0 scoop linux_amd64 fail ""
expect "an unknown platform" 1.2.0 v1.2.0 all windows_amd64 fail ""
# A wrong version fails each channel, and the other channels still run.
expect "a wrong version" 1.1.0 v1.2.0 all linux_amd64 fail ""
expect "a wrong version on macOS" 1.1.0 v1.2.0 all darwin_arm64 fail ""
# An archive that does not match checksums.txt fails the archive channel.
cp "$dir/files/checksums.txt" "$dir/checksums.good"
printf '%064d  beehest_1.2.0_linux_amd64.tar.gz\n' 0 > "$dir/files/checksums.txt"
expect "a wrong archive checksum" 1.2.0 v1.2.0 github linux_amd64 fail "installer nix "
cp "$dir/checksums.good" "$dir/files/checksums.txt"
expect "a prerelease of the version is another version" 1.2.0-rc.1 v1.2.0 docker linux_amd64 fail ""
run 1.1.0 v1.2.0 all linux_amd64
failed=$(sed -n 's/^check-channels: FAIL \([a-z]*\): .*/\1/p' "$dir/out" | tr '\n' ' ')
[ "$failed" = "archive installer image nix aur " ] && pass "each channel is named on failure" || fail "failed channels '$failed'"

# A prerelease does not reach the AUR: the channel is skipped with its reason.
run 1.3.0-rc.1 v1.3.0-rc.1 aur linux_amd64
if [ "$rc" = 0 ] && grep -qx 'check-channels: skip aur: a prerelease is not pushed to the AUR' "$dir/out" && ! grep -q '^docker ' "$FAKE_LOG"; then
	pass "a prerelease skips the AUR"
else
	fail "a prerelease and the AUR: rc=$rc: $(cat "$dir/out")"
fi

# The Nix command is the one of the docs: flakes switched on, at the tag.
run 1.2.0 v1.2.0 github linux_amd64
grep -q '^nix --extra-experimental-features nix-command flakes profile install --profile .* github:tobocop2/beehest/v1.2.0$' "$FAKE_LOG" && pass "nix installs the tag with flakes on" || fail "nix command: $(grep '^nix' "$FAKE_LOG")"

# The release workflow runs the check after the release, on linux and on macOS, and also when only the release job ran.
workflow=$root/.github/workflows/release.yaml
job() { yq -r ".jobs.channels$1" "$workflow"; }
[ "$(job '.needs')" = release ] && pass "the channel job needs the release" || fail "release.yaml: the channels job does not need the release job"
[ "$(job '.strategy.matrix.include[].platform' | tr '\n' ' ')" = "linux_amd64 darwin_arm64 " ] && pass "the channel job runs on linux and macOS" || fail "release.yaml: the channels job has the wrong platforms"
job '.steps[].run' | grep -Fqx 'sh scripts/check-channels.sh "$TAG" "${CHANNEL:-all}" "$PLATFORM"' && pass "release.yaml runs the check" || fail "release.yaml: no step runs scripts/check-channels.sh"

exit $status
