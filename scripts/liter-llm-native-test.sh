#!/bin/sh
# Check scripts/liter-llm-native.sh and scripts/lockrun.go with a stub go, curl and setup tool. The checks need no network. The helper is built with the real go.
#   real      the real setup tool of liter-llm, built from the module cache and given an unreachable address, finds the unpacked library in its own cache folder and downloads nothing
#   processor the platform of the archive takes its processor from the Go that builds, not from uname -m, and a processor with no pin stops the run
#   offline   a real setup tool that looks for another library cannot download it, and the run says why and publishes nothing
#   copy      a copy that fails after it wrote a part of the library stops the build before the setup tool runs, and the next run succeeds
#   owner     the build unpacks an archive whose owner the user cannot set
#   archive   the build downloads the archive once, checks its bytes against the pin, and the setup tool downloads nothing; a replaced archive, an archive without the
#             library, an archive that does not unpack and a failed fetch of the archive stop the build before the setup tool runs
#   publish   the first run builds once and links the published build; a second tree builds nothing and its link file is the same file content
#   race      two trees on an empty store both succeed and build once
#   leftover  a build folder that a dead builder left, with or without a pid file, does not block the next run and does not reach the published build
#   publish   (also) each build is published while another process holds the lock
#   lock      the helper holds the lock until the last process that shares it ends, refuses a second holder after its wait, and rejects a bad call
#   refusals  a release sum that is not the pin, a pin file without the asset, and a setup tool that writes no link file stop the run before anything is published
#   damage    a published build that lost its link file is replaced, and the run succeeds
#   cached    a run on a published build checks the release sum against the pin, and a sum that is not the pin or a fetch that fails stops it before the link file is copied
#   timeout   LITER_LLM_TEST_TIMEOUT seconds (300 by default) end a stuck test with a FAIL line
#   exit      a wait that ends and a build that fails give different messages, and neither leaves the helper folder in the store
#   guard     a store inside the working directory, the temp folder or the module cache, a store behind a symlink into them, and a relative store are refused
#             before any download
set -eu

here=$(cd "$(dirname "$0")" && pwd)
t=$(mktemp -d)
status=0

# The test stops itself after LITER_LLM_TEST_TIMEOUT seconds (300 by default). A stuck lock then fails the test with a named line and does not hang it.
limit=${LITER_LLM_TEST_TIMEOUT:-300}
main=$$
# kill_tree <pid>: SIGKILL the process and each descendant, children first.
kill_tree() {
	for c in $(pgrep -P "$1"); do kill_tree "$c"; done
	kill -9 "$1" 2> /dev/null || true
}
# watchdog: after the limit, kill what each child of the test runs, then the test. A shell runs a signal trap only after its foreground command ends, so a trap cannot stop a stuck command.
watchdog() {
	sleep "$limit"
	echo "FAIL the shell test ran longer than $limit seconds"
	for c in $(pgrep -P "$main"); do
		for d in $(pgrep -P "$c"); do kill_tree "$d"; done
	done
	kill -9 "$main"
}
watchdog &
watchdog_pid=$!

mkdir -p "$t/bin" "$t/tmp" "$t/modcache"
TMPDIR=$t/tmp
export TMPDIR
FAKE_LOG=$t/calls.log
FAKE_MODCACHE=$t/modcache
FAKE_PINS=$t/pins.sha256
FAKE_ARCHIVE=$t/archive.tar.gz
FAKE_BAD_ARCHIVE=$t/bad-archive.tar.gz
FAKE_NOLIB_ARCHIVE=$t/nolib-archive.tar.gz
FAKE_SETUP=$t/fake-setup
FAKE_LOCKRUN=$t/lockrun
FAKE_LN_LOG=$t/ln.log
# The processor that the stub go reports is the one of the real go, unless a check sets FAKE_GOARCH. The stub go env fails while the file FAKE_GO_BROKEN exists.
HOST_GOARCH=$(go env GOARCH)
FAKE_GO_BROKEN=$t/go-broken
export HOST_GOARCH FAKE_GO_BROKEN
export FAKE_ARCHIVE FAKE_LOG FAKE_MODCACHE FAKE_PINS FAKE_SETUP FAKE_LOCKRUN FAKE_LN_LOG
: > "$FAKE_LOG"
: > "$FAKE_LN_LOG"

# The archives: the good one holds the library in a folder, as the release does, and a note; the bad one has other bytes; the third holds no library.
mkdir -p "$t/pack/lib" "$t/pack2"
printf 'archive\n' > "$t/pack/lib/libliter_llm_ffi.a"
printf 'note\n' > "$t/pack/NOTES"
printf -- '-lc -lm\n' > "$t/pack/native-static-libs.txt"
printf 'other\n' > "$t/pack2/NOTES"
tar -czf "$FAKE_ARCHIVE" -C "$t/pack" lib NOTES native-static-libs.txt
tar -czf "$FAKE_NOLIB_ARCHIVE" -C "$t/pack2" NOTES
(cat "$FAKE_ARCHIVE"; printf 'swapped\n') > "$FAKE_BAD_ARCHIVE"
if command -v sha256sum > /dev/null 2>&1; then archive_sum=$(sha256sum "$FAKE_ARCHIVE" | awk '{ print $1 }'); else archive_sum=$(shasum -a 256 "$FAKE_ARCHIVE" | awk '{ print $1 }'); fi
nolib_sum=$(if command -v sha256sum > /dev/null 2>&1; then sha256sum "$FAKE_NOLIB_ARCHIVE"; else shasum -a 256 "$FAKE_NOLIB_ARCHIVE"; fi | awk '{ print $1 }')
# The pin file of the test pins the good archive for every asset of the real file.
awk -v s="$archive_sum" '/^#/ || NF != 2 { print; next } { print s "  " $2 }' "$here/liter-llm-native.sha256" > "$FAKE_PINS"

# The real setup tool, built with the real go from the module of the repository. The stub go hands it to the script for the test "real".
FAKE_REAL_SETUP=$t/real-setup
(cd "$here/.." && go build -o "$FAKE_REAL_SETUP" github.com/xberg-io/liter-llm/packages/go/v2/cmd/setup)
export FAKE_REAL_SETUP

# The stub go copies this binary when the script builds the helper.
go build -o "$FAKE_LOCKRUN" "$here/lockrun.go"

cat > "$t/bin/go" <<'EOF'
#!/bin/sh
case "$*" in
"list -m -f {{.Version}} "*) echo v2.8.1 ;;
"env GOMODCACHE") echo "$FAKE_MODCACHE" ;;
"env GOCACHE") echo "$FAKE_MODCACHE/gocache" ;;
"env GOARCH")
	[ ! -e "$FAKE_GO_BROKEN" ] || { echo "stub go: env failed" >&2; exit 7; }
	echo "${FAKE_GOARCH:-$HOST_GOARCH}"
	;;
"list -f {{.Name}}") echo literllm ;;
"build -o "*lockrun.go) cp "$FAKE_LOCKRUN" "$3" ;;
"build -o "*) cp "${FAKE_SETUP_BIN:-$FAKE_SETUP}" "$3" ;;
*) echo "stub go: unexpected arguments: $*" >&2; exit 2 ;;
esac
EOF
cat > "$t/bin/curl" <<'EOF'
#!/bin/sh
echo curl >> "$FAKE_LOG"
[ -z "${FAKE_CURL_FAIL:-}" ] || exit 22
out=
prev=
for a in "$@"; do
	[ "$prev" = -o ] && out=$a
	prev=$a
	url=$a
done
case $url in
*.sha256) ;;
*)
	[ -z "${FAKE_ARCHIVE_FAIL:-}" ] || exit 22
	echo archive >> "$FAKE_LOG"
	cp "${FAKE_CURL_ARCHIVE:-$FAKE_ARCHIVE}" "$out"
	exit 0
	;;
esac
[ -z "${FAKE_CURL_SUM:-}" ] || { echo "$FAKE_CURL_SUM"; exit 0; }
awk -v a="$(basename "$url" .sha256)" '$2 == a { print $1 }' "$FAKE_PINS"
EOF
cat > "$FAKE_SETUP" <<'EOF'
#!/bin/sh
# The stub of the setup tool: it finds the archive library under its home folder, as the real tool finds it in its cache folder, and writes a link file that names it.
# The real tool downloads when the library is missing; the stub logs that and fails. It takes a second, so two builds that run at once overlap.
echo run >> "$FAKE_LOG"
[ -z "${FAKE_SETUP_FAIL:-}" ] || { [ -z "${FAKE_SETUP_BREAKS_GO:-}" ] || : > "$FAKE_GO_BROKEN"; exit 3; }
while [ $# -gt 0 ]; do
	[ "$1" = -dir ] && dir=$2
	shift
done
# The real setup tool parses the package in the folder, so a folder with no stub.go that names the package fails here too.
grep -q '^package literllm$' "$dir/stub.go" || exit 4
sleep 1
lib=$(find "$HOME" -name libliter_llm_ffi.a | head -n 1)
[ -n "$lib" ] || { echo download >> "$FAKE_LOG"; exit 5; }
[ -z "${FAKE_SETUP_NOLINK:-}" ] || exit 0
printf 'package literllm\n// %s\n' "$lib" > "$dir/liter-llm_cgo_link.go"
EOF
# The holder starts a child that keeps the lock, then ends: the lock outlives the process that took it.
cat > "$t/holder.sh" <<'EOF'
#!/bin/sh
sleep 30 &
echo $! > "$1"
EOF
# The stub ln tries the lock when the script publishes a build, and records whether another process holds it. It then links as ln does.
cat > "$t/bin/ln" <<'EOF'
#!/bin/sh
for a in "$@"; do last=$a; done
rc=0
"$FAKE_LOCKRUN" -wait 0 "$last.lock" -- true > /dev/null 2>&1 || rc=$?
case $rc in
0) echo free >> "$FAKE_LN_LOG" ;;
75) echo held >> "$FAKE_LN_LOG" ;;
*) echo "error$rc" >> "$FAKE_LN_LOG" ;;
esac
exec /bin/ln "$@"
EOF
chmod +x "$t/bin/go" "$t/bin/curl" "$t/bin/ln" "$FAKE_SETUP" "$t/holder.sh"

mktree() {
	mkdir -p "$t/$1/scripts" "$t/$1/pkg"
	cp "$here/liter-llm-native.sh" "$here/lockrun.go" "$t/$1/scripts/"
	cp "$FAKE_PINS" "$t/$1/scripts/liter-llm-native.sha256"
}

# run <tree> <store>: run the script in the tree, with the stubs first on PATH. EXTRA_BIN names a folder of further stubs.
run() {
	(cd "$t/$1" && PATH=${EXTRA_BIN:+$EXTRA_BIN:}$t/bin:$PATH LITER_LLM_STORE=$2 sh scripts/liter-llm-native.sh pkg) > "$t/$1.out" 2>&1
}

# check <label> <command>...: the check passes when the command succeeds.
check() {
	label=$1
	shift
	if "$@"; then
		echo "ok   $label"
	else
		echo "FAIL $label"
		status=1
	fi
}

# calls <word> <number>: the stubs wrote the word to the log this many times.
calls() {
	[ "$(grep -c "^$1\$" "$FAKE_LOG" || true)" = "$2" ]
}

# rc <number> <command>...: the command ends with this exit code.
rc() {
	want=$1
	shift
	got=0
	"$@" > /dev/null 2>&1 || got=$?
	[ "$got" = "$want" ]
}

mktree tree1
mktree tree2
mktree tree3
mktree tree4
mktree tree5
mktree tree6

# publish: the first tree builds once, the second tree builds nothing and copies the same link file.
check "first run succeeds" run tree1 "$t/store1"
check "first run runs setup once" calls run 1
archive=$(find "$t/store1" -name libliter_llm_ffi.a | head -n 1)
before=$(ls -li "$archive")
check "second tree succeeds" run tree2 "$t/store1"
check "second tree does not run setup" calls run 1
check "the published archive is not rewritten" test "$before" = "$(ls -li "$archive")"
check "both trees get the same link file" cmp -s "$t/tree1/pkg/liter-llm_cgo_link.go" "$t/tree2/pkg/liter-llm_cgo_link.go"
check "the link file names the store" grep -q "$t/store1/" "$t/tree1/pkg/liter-llm_cgo_link.go"
check "the link file names an existing archive" test -e "$(sed -n 's|^// ||p' "$t/tree1/pkg/liter-llm_cgo_link.go")"
check "the published build is a symlink to the build folder" test "$(readlink "$(find "$t/store1" -maxdepth 1 -type l | head -n 1)")" = "$(basename "$(find "$t/store1" -maxdepth 1 -type d -name '*.build' | head -n 1)")"

# race: two trees on an empty store. The stub setup takes a second, so without the lock both builds run before either publishes.
: > "$FAKE_LOG"
run tree3 "$t/store2" &
p3=$!
run tree4 "$t/store2" &
p4=$!
r3=0
r4=0
wait $p3 || r3=$?
wait $p4 || r4=$?
check "two trees on an empty store both succeed" test "$r3$r4" = 00
check "only one of the two trees builds" calls run 1
check "one build is published" test "$(find "$t/store2" -maxdepth 1 -type l | wc -l | tr -d ' ')" = 1
check "a lost race leaves no second build folder" test "$(find "$t/store2" -maxdepth 1 -type d -name '*.build*' | wc -l | tr -d ' ')" = 1
check "both trees link the published build" cmp -s "$t/tree3/pkg/liter-llm_cgo_link.go" "$t/tree4/pkg/liter-llm_cgo_link.go"

# leftover: a builder died and left its build folder. Nothing marks the owner, so the next run takes the lock, removes the folder and builds again.
name=$(basename "$(find "$t/store1" -maxdepth 1 -type l | head -n 1)")
true &
dead=$!
wait $dead
mkdir -p "$t/store3/$name.build/shim"
echo "$dead" > "$t/store3/$name.build/pid"
echo half > "$t/store3/$name.build/shim/stale"
: > "$FAKE_LOG"
check "a run builds after a dead builder with a pid file" run tree5 "$t/store3"
check "the run built once" calls run 1
check "the file of the dead builder is not in the published build" test ! -e "$t/store3/$name.build/shim/stale"
check "the dead builder left no other folder" test "$(find "$t/store3" -maxdepth 1 -name "$name.*" ! -name '*.lock' | wc -l | tr -d ' ')" = 1
mkdir -p "$t/store4/$name.build"
: > "$FAKE_LOG"
check "a run builds after a build folder with no pid file" run tree6 "$t/store4"
check "that run built once" calls run 1
check "that run published a build" test -e "$t/store4/$name/shim/liter-llm_cgo_link.go"

# archive: the build downloads the archive itself, once, and the setup tool downloads nothing.
mktree tree16
mktree tree17
mktree tree18
mktree tree19
mktree tree20
mktree tree21
: > "$FAKE_LOG"
check "a build from the pinned archive succeeds" run tree16 "$t/store11"
check "the setup tool ran once" calls run 1
check "the setup tool downloaded nothing" calls download 0
check "the build downloaded the archive once" calls archive 1
check "the build fetched the sum twice" calls curl 3
check "the unpacked library is in the published build" test -n "$(find "$t/store11" -name libliter_llm_ffi.a)"
check "the entries of the archive are flattened" test -z "$(find "$t/store11" -path '*/lib/libliter_llm_ffi.a')"
check "the archive is not left in the published build" test -z "$(find "$t/store11" -name '*.tar.gz')"
FAKE_ARCHIVE_FAIL=1
export FAKE_ARCHIVE_FAIL
: > "$FAKE_LOG"
check "a run fails when the fetch of the archive fails" test "$(run tree20 "$t/store15" || echo failed)" = failed
check "a failed fetch of the archive is named" grep -q "the fetch of .*tar.gz failed" "$t/tree20.out"
check "a failed fetch of the archive does not start the setup tool" calls run 0
check "a failed fetch of the archive publishes nothing" test -z "$(find "$t/store15" -maxdepth 1 -type l)"
unset FAKE_ARCHIVE_FAIL
FAKE_CURL_ARCHIVE=$FAKE_BAD_ARCHIVE
export FAKE_CURL_ARCHIVE
: > "$FAKE_LOG"
check "a run fails when the archive is not the pinned one" test "$(run tree17 "$t/store12" || echo failed)" = failed
check "a replaced archive is named" grep -q "the archive .* sums to" "$t/tree17.out"
check "a replaced archive does not start the setup tool" calls run 0
check "a replaced archive publishes nothing" test -z "$(find "$t/store12" -maxdepth 1 -type l)"
FAKE_CURL_ARCHIVE=$FAKE_NOLIB_ARCHIVE
awk -v s="$nolib_sum" '/^#/ || NF != 2 { print; next } { print s "  " $2 }' "$here/liter-llm-native.sha256" > "$t/tree18/scripts/liter-llm-native.sha256"
cp "$t/tree18/scripts/liter-llm-native.sha256" "$FAKE_PINS"
: > "$FAKE_LOG"
check "a run fails when the archive holds no library" test "$(run tree18 "$t/store13" || echo failed)" = failed
check "a missing library is named" grep -q "holds no libliter_llm_ffi.a" "$t/tree18.out"
check "a missing library does not start the setup tool" calls run 0
FAKE_CURL_ARCHIVE=$t/not-an-archive
printf 'plain\n' > "$FAKE_CURL_ARCHIVE"
if command -v sha256sum > /dev/null 2>&1; then plain_sum=$(sha256sum "$FAKE_CURL_ARCHIVE" | awk '{ print $1 }'); else plain_sum=$(shasum -a 256 "$FAKE_CURL_ARCHIVE" | awk '{ print $1 }'); fi
awk -v s="$plain_sum" '/^#/ || NF != 2 { print; next } { print s "  " $2 }' "$here/liter-llm-native.sha256" > "$t/tree19/scripts/liter-llm-native.sha256"
cp "$t/tree19/scripts/liter-llm-native.sha256" "$FAKE_PINS"
: > "$FAKE_LOG"
check "a run fails when the archive does not unpack" test "$(run tree19 "$t/store14" || echo failed)" = failed
check "an archive that does not unpack is named" grep -q "does not unpack" "$t/tree19.out"
check "an archive that does not unpack does not start the setup tool" calls run 0
unset FAKE_CURL_ARCHIVE
awk -v s="$archive_sum" '/^#/ || NF != 2 { print; next } { print s "  " $2 }' "$here/liter-llm-native.sha256" > "$FAKE_PINS"

# real: the real setup tool reads the library from its own cache folder, so a library that sits in another folder makes it download, and the unreachable address makes that fail.
FAKE_SETUP_BIN=$FAKE_REAL_SETUP
LITER_LLM_GO_NATIVE_BASE_URL=http://127.0.0.1:1
export FAKE_SETUP_BIN LITER_LLM_GO_NATIVE_BASE_URL
: > "$FAKE_LOG"
check "a build with the real setup tool and an unreachable address succeeds" run tree21 "$t/store16"
check "the real setup tool wrote the link file" test -s "$t/store16/"*.build/shim/liter-llm_cgo_link.go
check "the link file of the real setup tool names the unpacked library" grep -q "$t/store16/" "$t/store16/"*.build/shim/liter-llm_cgo_link.go
unset FAKE_SETUP_BIN LITER_LLM_GO_NATIVE_BASE_URL

# publish under the lock: each build so far was published while another process held the lock, and the log is not empty.
check "every build was published while the lock was held" test "$(tr '\n' ' ' < "$FAKE_LN_LOG")" = "held held held held held held "

# copy: cp fails after it wrote a part of the library, as on a full disk.
mktree tree22
mkdir "$t/fullcp"
cat > "$t/fullcp/cp" <<'EOF'
#!/bin/sh
for a in "$@"; do last=$a; done
case $last in
*/liter-llm/go/*)
	printf 'arch' > "${last%/}/libliter_llm_ffi.a"
	echo "cp: error writing: No space left on device" >&2
	exit 1
	;;
esac
exec /bin/cp "$@"
EOF
chmod +x "$t/fullcp/cp"
EXTRA_BIN=$t/fullcp
: > "$FAKE_LOG"
check "a run fails when the copy of the library fails" test "$(run tree22 "$t/store17" || echo failed)" = failed
check "a failed copy does not start the setup tool" calls run 0
check "a failed copy publishes nothing" test -z "$(find "$t/store17" -maxdepth 1 -type l)"
check "a failed copy writes no link file" test ! -e "$t/tree22/pkg/liter-llm_cgo_link.go"
unset EXTRA_BIN
check "the run after a failed copy succeeds" run tree22 "$t/store17"

# owner: the release archive records another owner. Root in a user namespace with one user id cannot set it, so tar fails there unless it keeps the owner.
mktree tree23
mkdir "$t/roottar"
REAL_TAR=$(command -v tar)
export REAL_TAR
cat > "$t/roottar/tar" <<'EOF'
#!/bin/sh
case " $* " in
*" --no-same-owner "*) exec "$REAL_TAR" "$@" ;;
esac
echo "tar: Cannot change ownership to uid 1001, gid 1001: Invalid argument" >&2
exit 2
EOF
chmod +x "$t/roottar/tar"
EXTRA_BIN=$t/roottar
check "a build succeeds where the owner of the archive cannot be set" run tree23 "$t/store18"
unset EXTRA_BIN

# processor: uname names another processor than the one that Go builds for, as with an amd64 Go on an arm64 Mac. The real setup tool takes the processor of Go.
mktree tree24
mkdir "$t/otherarch"
REAL_UNAME=$(command -v uname)
case $HOST_GOARCH in
amd64) OTHER_ARCH=aarch64 OTHER_GOARCH=arm64 ;;
*) OTHER_ARCH=x86_64 OTHER_GOARCH=amd64 ;;
esac
export REAL_UNAME OTHER_ARCH
cat > "$t/otherarch/uname" <<'EOF'
#!/bin/sh
[ "$*" = -m ] && { echo "$OTHER_ARCH"; exit 0; }
exec "$REAL_UNAME" "$@"
EOF
chmod +x "$t/otherarch/uname"
EXTRA_BIN=$t/otherarch
FAKE_SETUP_BIN=$FAKE_REAL_SETUP
export FAKE_SETUP_BIN
check "a Go of another processor than uname -m names builds with the real setup tool" run tree24 "$t/store19"
unset EXTRA_BIN FAKE_SETUP_BIN

# published <store> <pattern>: the store holds one published build, and its name matches the pattern.
published() {
	case $(find "$1" -maxdepth 1 -type l) in
	$2) return 0 ;;
	*) return 1 ;;
	esac
}
case $(uname -s) in
Darwin) arm_name=arm64 ;;
*) arm_name=aarch64 ;;
esac
mktree tree25
mktree tree26
mktree tree27
FAKE_GOARCH=amd64
export FAKE_GOARCH
check "a build for an amd64 Go succeeds" run tree25 "$t/store20"
check "an amd64 Go gets the x86_64 archive" published "$t/store20" "*-x86_64*"
FAKE_GOARCH=arm64
check "a build for an arm64 Go succeeds" run tree26 "$t/store21"
check "an arm64 Go gets the archive of that processor" published "$t/store21" "*-$arm_name*"
FAKE_GOARCH=riscv64
check "a run fails for a Go of a processor with no archive" test "$(run tree27 "$t/store22" || echo failed)" = failed
check "a processor with no archive is named" grep -q "no native archive is pinned for riscv64" "$t/tree27.out"
unset FAKE_GOARCH

# offline: the stub go names another processor than the one of the real setup tool, so the tool looks for another library than the one the script unpacked.
# The run names an address for the script; the tool must not get it.
mktree tree28
FAKE_GOARCH=$OTHER_GOARCH
FAKE_SETUP_BIN=$FAKE_REAL_SETUP
LITER_LLM_GO_NATIVE_BASE_URL=http://127.0.0.1:1/mirror
export FAKE_GOARCH FAKE_SETUP_BIN LITER_LLM_GO_NATIVE_BASE_URL
check "a run fails when the setup tool looks for another library" test "$(run tree28 "$t/store23" || echo failed)" = failed
check "the setup tool does not get the address of the run" test -z "$(grep 'GET http://127.0.0.1:1' "$t/tree28.out" || true)"
check "the message says that the tool looked for another library" grep -q "the tool looked for another library" "$t/tree28.out"
check "the message names the processor of Go" grep -q "go env GOARCH says $OTHER_GOARCH" "$t/tree28.out"
check "a setup tool that looks for another library publishes nothing" test -z "$(find "$t/store23" -maxdepth 1 -type l)"
unset FAKE_GOARCH FAKE_SETUP_BIN LITER_LLM_GO_NATIVE_BASE_URL

# A go env that no longer works after the setup tool failed takes nothing from the messages, and the run keeps the code of the tool.
mktree tree29
FAKE_SETUP_FAIL=1
FAKE_SETUP_BREAKS_GO=1
export FAKE_SETUP_FAIL FAKE_SETUP_BREAKS_GO
check "a run fails when the setup tool fails and go env stops working" test "$(run tree29 "$t/store24" || echo failed)" = failed
check "the first message stays when go env stops working" grep -q "the setup tool failed" "$t/tree29.out"
check "the second message stays when go env stops working" grep -q "the tool looked for another library" "$t/tree29.out"
check "the run keeps the code of the setup tool" grep -q "failed with code 3" "$t/tree29.out"
unset FAKE_SETUP_FAIL FAKE_SETUP_BREAKS_GO
rm -f "${FAKE_GO_BROKEN:?}"

# refusals before a build: a release sum that differs from the pin, a pin file with no sum for the asset, and a setup tool that writes no link file.
mktree tree9
mktree tree10
mktree tree11
: > "$t/tree10/scripts/liter-llm-native.sha256"
: > "$FAKE_LOG"
FAKE_CURL_SUM=0000000000000000000000000000000000000000000000000000000000000000
export FAKE_CURL_SUM
check "a run fails when the release sum is not the pin" test "$(run tree9 "$t/store7" || echo failed)" = failed
check "a changed release sum is named" grep -q "the release publishes 0000" "$t/tree9.out"
check "a changed release sum starts no build" calls run 0
unset FAKE_CURL_SUM
check "a run fails when the pin file has no sum for the asset" test "$(run tree10 "$t/store8" || echo failed)" = failed
check "a missing pin is named" grep -q "has no sum for" "$t/tree10.out"
check "a missing pin starts no build" calls run 0
FAKE_SETUP_NOLINK=1
export FAKE_SETUP_NOLINK
check "a run fails when the setup tool writes no link file" test "$(run tree11 "$t/store9" || echo failed)" = failed
check "a missing link file is named" grep -q "the setup tool wrote no" "$t/tree11.out"
check "a missing link file publishes nothing" test -z "$(find "$t/store9" -maxdepth 1 -type l)"
unset FAKE_SETUP_NOLINK

# damage: a published build that lost its link file is replaced by a new build, and the run that finds it succeeds.
mktree tree12
check "a run publishes a build to damage" run tree12 "$t/store10"
published_link=$(find "$t/store10" -maxdepth 1 -type l | head -n 1)
rm -f "$published_link/shim/liter-llm_cgo_link.go"
: > "$FAKE_LOG"
check "a run succeeds after the published build lost its link file" run tree12 "$t/store10"
check "that run built again" calls run 1
check "the replaced build has its link file" test -e "$published_link/shim/liter-llm_cgo_link.go"
check "the replaced build is a symlink to a build folder" test -L "$published_link" -a -d "$published_link"

# cached: a run that finds a published build checks the release sum against the pin too. A changed sum stops it before it copies the link file.
mktree tree13
mktree tree14
: > "$FAKE_LOG"
check "a run with the right sum succeeds on a published build" run tree13 "$t/store10"
check "a run on a published build fetches the release sum" calls curl 1
check "a run on a published build builds nothing" calls run 0
FAKE_CURL_SUM=0000000000000000000000000000000000000000000000000000000000000000
export FAKE_CURL_SUM
: > "$FAKE_LOG"
check "a run fails on a published build when the release sum is not the pin" test "$(run tree14 "$t/store10" || echo failed)" = failed
check "a changed release sum is named on a published build" grep -q "the release publishes 0000" "$t/tree14.out"
check "a changed release sum on a published build copies no link file" test ! -e "$t/tree14/pkg/liter-llm_cgo_link.go"
check "a changed release sum on a published build starts no build" calls run 0
unset FAKE_CURL_SUM
mktree tree15
FAKE_CURL_FAIL=1
export FAKE_CURL_FAIL
: > "$FAKE_LOG"
check "a run fails on a published build when the fetch of the release sum fails" test "$(run tree15 "$t/store10" || echo failed)" = failed
check "a failed fetch is named" grep -q "the fetch of .* failed" "$t/tree15.out"
check "a failed fetch does not report an empty sum" test -z "$(grep 'the release publishes' "$t/tree15.out" || true)"
check "a failed fetch copies no link file" test ! -e "$t/tree15/pkg/liter-llm_cgo_link.go"
unset FAKE_CURL_FAIL

# lock: the helper is the whole mechanism, so each way out of it is checked with the helper alone.
lock=$t/lockfile
"$FAKE_LOCKRUN" -wait 5 "$lock" -- sleep 30 &
holder=$!
n=0
while [ ! -e "$lock" ] && [ $n -lt 100 ]; do sleep 0.1; n=$((n + 1)); done
sleep 0.3
check "a second holder times out with code 75 while the first lives" rc 75 "$FAKE_LOCKRUN" -wait 1 "$lock" -- true
kill -9 "$holder"
wait "$holder" 2> /dev/null || true
check "the lock is free after the holder is killed" rc 0 "$FAKE_LOCKRUN" -wait 5 "$lock" -- true
"$FAKE_LOCKRUN" -wait 5 "$lock" -- "$t/holder.sh" "$t/orphan.pid"
n=0
while [ ! -s "$t/orphan.pid" ] && [ $n -lt 100 ]; do sleep 0.1; n=$((n + 1)); done
check "the lock is held after the command ended while its child lives" rc 75 "$FAKE_LOCKRUN" -wait 1 "$lock" -- true
kill -9 "$(cat "$t/orphan.pid")"
check "the lock is free after the last child is killed" rc 0 "$FAKE_LOCKRUN" -wait 5 "$lock" -- true
check "a call with no command exits with code 2" rc 2 "$FAKE_LOCKRUN" "$lock"
check "a call with no double dash exits with code 2" rc 2 "$FAKE_LOCKRUN" "$lock" true false
check "a lock file in a missing folder exits with code 2" rc 2 "$FAKE_LOCKRUN" "$t/missing/lockfile" -- true
check "a missing command exits with code 127" rc 127 "$FAKE_LOCKRUN" "$lock" -- "$t/no-such-command"

# exit codes: the script tells a wait that ends (code 75 of the helper) from a build that fails, and leaves no helper folder behind.
mktree tree7
mktree tree8
mkdir -p "$t/store5"
name=$(basename "$(find "$t/store1" -maxdepth 1 -type l | head -n 1)")
"$FAKE_LOCKRUN" -wait 5 "$t/store5/$name.lock" -- sleep 30 &
holder=$!
n=0
while [ ! -e "$t/store5/$name.lock" ] && [ $n -lt 100 ]; do sleep 0.1; n=$((n + 1)); done
sleep 0.3
: > "$FAKE_LOG"
LITER_LLM_LOCK_WAIT=1
export LITER_LLM_LOCK_WAIT
check "a run fails while another process holds the lock" test "$(run tree7 "$t/store5" || echo failed)" = failed
check "a lock wait that ends is reported as a wait" grep -q "another run holds" "$t/tree7.out"
check "a lock wait that ends builds nothing" calls run 0
check "a lock wait that ends leaves no helper folder" test -z "$(find "$t/store5" -maxdepth 1 -name 'lockrun.*')"
unset LITER_LLM_LOCK_WAIT
kill -9 "$holder"
wait "$holder" 2> /dev/null || true
FAKE_SETUP_FAIL=1
export FAKE_SETUP_FAIL
check "a run fails when the build fails" test "$(run tree8 "$t/store6" || echo failed)" = failed
check "a failed build is reported with its code" grep -q "failed with code 3" "$t/tree8.out"
check "a failed build leaves no helper folder" test -z "$(find "$t/store6" -maxdepth 1 -name 'lockrun.*')"
unset FAKE_SETUP_FAIL

# guard: each refused store stops the script before the download and before setup.
ln -s "$t/tmp" "$t/tmplink"
# refused <store> <message pattern>: the script fails with the message, and it calls no stub.
refused() {
	: > "$FAKE_LOG"
	if run tree1 "$1"; then
		return 1
	fi
	grep -q -E "$2" "$t/tree1.out" && [ ! -s "$FAKE_LOG" ]
}
check "refuses a store inside the temp folder" refused "$t/tmp/store" "is inside"
check "refuses the temp folder itself" refused "$t/tmp" "is inside"
check "refuses a store inside the module cache" refused "$t/modcache/store" "is inside"
check "refuses a store inside the working directory" refused "$t/tree1/store" "is inside"
check "refuses a store behind a symlink into the temp folder" refused "$t/tmplink/store" "is inside"
check "refuses a relative store" refused "store" "must be an absolute path"
check "a relative store makes no folder in the working directory" test ! -e "$t/tree1/store"

kill_tree "$watchdog_pid"
if [ "$status" -eq 0 ]; then echo "liter-llm-native-test: all checks passed"; fi
exit "$status"
