#!/bin/sh
# Check scripts/liter-llm-native.sh with a stub go, curl and setup tool. The checks need no network and no Go build.
#   publish   the first run builds once and links the published build; a second tree builds nothing and its link file is the same file content
#   race      two trees on an empty store both succeed, publish one build and write the same link file
#   guard     a store inside the working directory, the temp folder or the module cache, a store behind a symlink into them, and a relative store are refused
#             before any download
set -eu

here=$(cd "$(dirname "$0")" && pwd)
t=$(mktemp -d)
status=0

mkdir -p "$t/bin" "$t/tmp" "$t/modcache"
TMPDIR=$t/tmp
export TMPDIR
FAKE_LOG=$t/calls.log
FAKE_MODCACHE=$t/modcache
FAKE_PINS=$here/liter-llm-native.sha256
FAKE_SETUP=$t/fake-setup
export FAKE_LOG FAKE_MODCACHE FAKE_PINS FAKE_SETUP
: > "$FAKE_LOG"

cat > "$t/bin/go" <<'EOF'
#!/bin/sh
case "$*" in
"list -m -f {{.Version}} "*) echo v2.8.1 ;;
"env GOMODCACHE") echo "$FAKE_MODCACHE" ;;
"env GOCACHE") echo "$FAKE_MODCACHE/gocache" ;;
"list -f {{.Name}}") echo literllm ;;
"build -o "*) cp "$FAKE_SETUP" "$3" ;;
*) echo "stub go: unexpected arguments: $*" >&2; exit 2 ;;
esac
EOF
cat > "$t/bin/curl" <<'EOF'
#!/bin/sh
echo curl >> "$FAKE_LOG"
for a in "$@"; do url=$a; done
awk -v a="$(basename "$url" .sha256)" '$2 == a { print $1 }' "$FAKE_PINS"
EOF
cat > "$FAKE_SETUP" <<'EOF'
#!/bin/sh
# The stub of the setup tool: it writes an archive and a link file that names the archive, both under its home folder.
echo run >> "$FAKE_LOG"
while [ $# -gt 0 ]; do
	[ "$1" = -dir ] && dir=$2
	shift
done
sleep 1
if [ -n "${FAKE_RIVAL:-}" ]; then
	# A rival publishes its own build while this build runs: HOME is <store>/<version>-<platform>.build/home.
	build=$(dirname "$HOME")
	store=$(dirname "$build")
	name=$(basename "$build" .build)
	mkdir -p "$store/rival/shim"
	printf 'package literllm\n// rival\n' > "$store/rival/shim/liter-llm_cgo_link.go"
	ln -s rival "$store/$name"
fi
mkdir -p "$HOME/lib/static"
printf 'archive\n' > "$HOME/lib/static/libliter_llm_ffi.a"
printf 'package literllm\n// %s\n' "$HOME/lib/static/libliter_llm_ffi.a" > "$dir/liter-llm_cgo_link.go"
EOF
# The stub of cat reads the pid file of a build folder like cat does. When FAKE_FINISH is set, it first publishes the build folder, as a builder that ends
# between the two checks of the script does: the builder publishes, then it ends.
cat > "$t/bin/cat" <<'EOF'
#!/bin/sh
case "$1" in
*.build/pid)
	if [ -n "${FAKE_FINISH:-}" ]; then
		build=${1%/pid}
		ln -s "$(basename "$build")" "${build%.build}" 2> /dev/null || true
	fi
	if [ -n "${FAKE_TAKEOVER:-}" ]; then
		n=$(/bin/cat "$FAKE_STATE" 2> /dev/null || echo 0)
		echo $((n + 1)) > "$FAKE_STATE"
		build=${1%/pid}
		if [ "$n" = 0 ]; then
			# Another run read the same dead owner first. It takes the token, moves the folder aside and starts a new build, whose owner is alive.
			# This run reads the dead owner after that: the stub prints the old pid.
			mkdir "$build.takeover.$FAKE_DEAD"
			mv "$build" "$build.gone.$FAKE_DEAD"
			mkdir "$build" "$build/shim"
			echo "$FAKE_LIVE" > "$build/pid"
			printf 'package literllm\n// takeover\n' > "$build/shim/liter-llm_cgo_link.go"
			echo "$FAKE_DEAD"
			exit 0
		fi
		# The new build ends: it publishes.
		ln -s "$(basename "$build")" "${build%.build}" 2> /dev/null || true
	fi
	;;
esac
exec /bin/cat "$@"
EOF
chmod +x "$t/bin/go" "$t/bin/curl" "$t/bin/cat" "$FAKE_SETUP"

mktree() {
	mkdir -p "$t/$1/scripts" "$t/$1/pkg"
	cp "$here/liter-llm-native.sh" "$here/liter-llm-native.sha256" "$t/$1/scripts/"
}

# run <tree> <store>: run the script in the tree, with the stubs first on PATH.
run() {
	(cd "$t/$1" && PATH=$t/bin:$PATH LITER_LLM_STORE=$2 sh scripts/liter-llm-native.sh pkg) > "$t/$1.out" 2>&1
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

mktree tree1
mktree tree2
mktree tree3
mktree tree4
mktree tree5
mktree tree6
mktree tree7
mktree tree8

# publish: the first tree builds once, the second tree builds nothing and copies the same link file.
check "first run succeeds" run tree1 "$t/store1"
check "first run runs setup once" calls run 1
check "first run checks the published sum once" calls curl 1
archive=$(find "$t/store1" -name libliter_llm_ffi.a | head -n 1)
before=$(ls -li "$archive")
check "second tree succeeds" run tree2 "$t/store1"
check "second tree does not run setup" calls run 1
check "second tree does not download" calls curl 1
check "the published archive is not rewritten" test "$before" = "$(ls -li "$archive")"
check "both trees get the same link file" cmp -s "$t/tree1/pkg/liter-llm_cgo_link.go" "$t/tree2/pkg/liter-llm_cgo_link.go"
check "the link file names the store" grep -q "$t/store1/" "$t/tree1/pkg/liter-llm_cgo_link.go"
check "the link file names an existing archive" test -e "$(sed -n 's|^// ||p' "$t/tree1/pkg/liter-llm_cgo_link.go")"

# race: two trees on an empty store, the stub setup takes a second, so both builds run before either publishes.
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

# publish: a build that finds another build already published does not replace it, and its tree links the published build.
: > "$FAKE_LOG"
FAKE_RIVAL=1
export FAKE_RIVAL
check "a build that meets a published rival succeeds" run tree5 "$t/store3"
unset FAKE_RIVAL
check "the rival stays published" test "$(readlink "$(find "$t/store3" -maxdepth 1 -type l | head -n 1)")" = rival
check "nothing is written into the published folder" test "$(find "$t/store3/rival" -mindepth 1 -maxdepth 1 | wc -l | tr -d ' ')" = 1
check "the tree links the rival" grep -q '^// rival$' "$t/tree5/pkg/liter-llm_cgo_link.go"

# owner: a build folder whose builder is gone is moved aside, and the run builds again.
name=$(basename "$(find "$t/store1" -maxdepth 1 -type l | head -n 1)")
mkdir -p "$t/store4/$name.build"
true &
dead=$!
wait $dead
echo "$dead" > "$t/store4/$name.build/pid"
: > "$FAKE_LOG"
check "a run takes over the build folder of a dead builder" run tree6 "$t/store4"
check "the dead builder's folder is moved aside" test "$(find "$t/store4" -maxdepth 1 -name "$name.build.gone.*" | wc -l | tr -d ' ')" = 1
check "the run built once" calls run 1

# finished: a builder that publishes and ends between the two checks of another run keeps its published build. The other run neither moves it nor builds.
mkdir -p "$t/store6/$name.build/shim"
printf 'package literllm\n// finished\n' > "$t/store6/$name.build/shim/liter-llm_cgo_link.go"
echo "$dead" > "$t/store6/$name.build/pid"
: > "$FAKE_LOG"
FAKE_FINISH=1
export FAKE_FINISH
check "a run meets a builder that has just published" run tree7 "$t/store6"
unset FAKE_FINISH
check "the published build is not moved aside" test "$(find "$t/store6" -maxdepth 1 -name '*.gone.*' | wc -l | tr -d ' ')" = 0
check "the run does not build again" calls run 0
check "the run links the published build" grep -q '^// finished$' "$t/tree7/pkg/liter-llm_cgo_link.go"

# takeover: a run that read a dead owner too late does not move the new build folder of the run that took over. The stub of cat makes the first run take over
# between the read and the move, and publishes the new build on the next read.
mkdir -p "$t/store7/$name.build"
echo "$dead" > "$t/store7/$name.build/pid"
: > "$FAKE_LOG"
FAKE_TAKEOVER=1
FAKE_DEAD=$dead
FAKE_LIVE=$$
FAKE_STATE=$t/takeover.state
export FAKE_TAKEOVER FAKE_DEAD FAKE_LIVE FAKE_STATE
check "a run that reads a dead owner too late succeeds" run tree8 "$t/store7"
unset FAKE_TAKEOVER FAKE_DEAD FAKE_LIVE FAKE_STATE
check "only the run that took over moved a folder aside" test "$(find "$t/store7" -maxdepth 1 -name '*.gone.*' | wc -l | tr -d ' ')" = 1
check "the run does not build" calls run 0
check "the run links the build of the run that took over" grep -q '^// takeover$' "$t/tree8/pkg/liter-llm_cgo_link.go"

# guard: each refused store stops the script before the download and before setup.
ln -s "$t/tmp" "$t/tmplink"
refused() {
	: > "$FAKE_LOG"
	if run tree1 "$1"; then
		return 1
	fi
	grep -q -E "is inside|absolute path" "$t/tree1.out" && [ ! -s "$FAKE_LOG" ]
}
check "refuses a store inside the temp folder" refused "$t/tmp/store"
check "refuses the temp folder itself" refused "$t/tmp"
check "refuses a store inside the module cache" refused "$t/modcache/store"
check "refuses a store inside the working directory" refused "$t/tree1/store"
check "refuses a store behind a symlink into the temp folder" refused "$t/tmplink/store"
check "refuses a relative store" refused "store"

if [ "$status" -eq 0 ]; then echo "liter-llm-native-test: all checks passed"; fi
exit "$status"
