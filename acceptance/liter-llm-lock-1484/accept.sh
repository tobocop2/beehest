#!/bin/sh
# Acceptance of the build lock of the shared liter-llm native store (#1484, fixes #1479).
#
#   accept.sh <label> <sut-dir> <out-dir> [repeats]
#
# <sut-dir> holds the files of one commit: Makefile, scripts/liter-llm-native.sh, scripts/liter-llm-native.sha256 (and scripts/lockrun.go when the commit has one).
# The script runs the target `liter-llm-native` of that commit with a stub go, curl and setup tool. Nothing downloads and nothing links for real.
#
# The stub setup tool models liter-llm v2.8.1 cmd/setup (read at ~/go/pkg/mod/github.com/xberg-io/liter-llm/packages/go/v2@v2.8.1/cmd/setup/main.go):
#   - it skips the extract when the archive exists in <cache>/liter-llm/go/<version>/<platform> (line 92), even when another run still writes it;
#   - the extract opens the archive with O_TRUNC and writes it in place (line 329);
#   - every run copies the archive to <cache>/static with os.Create, which truncates the file and writes it again (copyFile, line 372);
#   - the link file names <cache>/static/libliter_llm_ffi.a.
# The oracle is not the code under test: the harness makes the reference archive from /dev/urandom, and a link is good only when `cmp` finds the archive that the
# link file names equal to the reference, in 25 reads that span one second.
#
# Cells (each is red or green for one repeat; one line CELL for each repeat, one line COUNT for each cell):
#   single      control: one run and its link. Red means the instrument is broken.
#   pair        two trees start on an empty store, the second as soon as the first archive exists
#   probe       one tree links while another tree runs the target again 6 to 9 times
#   killrace    the builder is killed with SIGKILL (its whole process group) after 2 to 10 chunks, then six runs start at once
#   twodead     two builders in a row are killed, then one run
#   pidreuse    the store holds a dead builder of the 8c1648cf layout: folder with the pid file of a dead pid and the takeover token of that pid
#   nopid       the store holds a build folder with no pid file
#   killheld    the builder is killed with SIGKILL but its setup tool lives on (an orphan that still writes), then six runs start at once
#
# Every tree, store and log of a repeat lies under <out-dir>/work.XXXXXX. The EXIT trap removes it and keeps the logs in <out-dir>.
set -u

descend() {
	for c in $(pgrep -P "$1"); do descend "$c"; done
	echo "$1"
}

# kill_tree <pid>: SIGKILL the process and every descendant, from a snapshot taken before the first kill. The shell has no job control here, so no process group exists.
kill_tree() {
	for p in $(descend "$1"); do kill -9 "$p" 2> /dev/null || true; done
}

label=${1:?usage: accept.sh <label> <sut-dir> <out-dir> [repeats]}
sut=${2:?}
out=${3:?}
reps=${4:-10}
timeout_bin=timeout
mkdir -p "$out"
W=$(mktemp -d "$out/work.XXXXXX")
REAL_GO=$(command -v go || true)
PKG=internal/agent/literllm
if [ -f "$sut/scripts/lockrun.go" ] && [ -z "$REAL_GO" ]; then
	echo "accept.sh: the commit has scripts/lockrun.go and no go is on the PATH"
	exit 2
fi

cleanup() {
	for p in $(jobs -p 2> /dev/null); do kill_tree "$p"; done
	case $W in
	"$out"/work.*) rm -rf "$W" ;;
	esac
}
trap cleanup EXIT
trap 'exit 143' TERM HUP INT

mkdir -p "$W/bin"
FAKE_REF=$W/ref.bin
dd if=/dev/urandom of="$FAKE_REF" bs=262144 count=16 2> /dev/null
FAKE_SETUP=$W/bin/fake-setup
export FAKE_REF FAKE_SETUP
export FAKE_REALGO=$REAL_GO

cat > "$W/bin/go" <<'EOF'
#!/bin/sh
case "$*" in
"list -m -f {{.Version}} "*) echo v2.8.1 ;;
"env GOMODCACHE") echo "$FAKE_MODCACHE" ;;
"env GOCACHE") echo "$FAKE_MODCACHE/gocache" ;;
"list -f {{.Name}}") echo literllm ;;
"build -o "*) cp "$FAKE_SETUP" "$3" ;;
"run "*cmd/setup*) shift; shift; exec "$FAKE_SETUP" "$@" ;;
"run "*lockrun.go*)
	# go run puts GOROOT/bin first on the PATH of the command it starts, which would hide this stub from the script. Build the helper and run the binary.
	shift
	src=$1
	shift
	bin=$FAKE_DIR/lockrun
	if [ ! -x "$bin" ]; then
		"$FAKE_REALGO" build -o "$bin.$$" "$src" && mv -f "$bin.$$" "$bin"
	fi
	exec "$bin" "$@"
	;;
*) echo "stub go: unexpected arguments: $*" >&2; exit 2 ;;
esac
EOF
cat > "$W/bin/curl" <<'EOF'
#!/bin/sh
for a in "$@"; do url=$a; done
awk -v a="$(basename "$url" .sha256)" '$2 == a { print $1 }' "$FAKE_PINS"
EOF
cat > "$FAKE_SETUP" <<'EOF'
#!/bin/sh
# The stub of the setup tool. It writes the reference archive in 16 chunks, as v2.8.1 does: in place, after a truncate.
echo "$$" > "$FAKE_DIR/setup.pid.$$"
echo run >> "$FAKE_DIR/calls.log"
while [ $# -gt 0 ]; do
	[ "$1" = -dir ] && dir=$2
	shift
done
case $(uname -m) in x86_64 | amd64) a=x86_64 ;; *) a=aarch64 ;; esac
cdir=${XDG_CACHE_HOME:-$HOME/.cache}/liter-llm/go/v2.8.1/linux-$a
lib=$cdir/libliter_llm_ffi.a
chunk() {
	dd if="$1" of="$2" bs=262144 skip="$3" seek="$3" count=1 conv=notrunc 2> /dev/null
}
if [ ! -f "$lib" ]; then
	mkdir -p "$cdir"
	: > "$lib"
	i=0
	while [ $i -lt 16 ]; do
		chunk "$FAKE_REF" "$lib" $i
		echo $i >> "$FAKE_DIR/chunks"
		sleep 0.03
		i=$((i + 1))
	done
fi
st=$cdir/static
mkdir -p "$st"
: > "$st/libliter_llm_ffi.a"
i=0
while [ $i -lt 16 ]; do
	chunk "$lib" "$st/libliter_llm_ffi.a" $i
	sleep 0.02
	i=$((i + 1))
done
printf 'package literllm\n// %s\n' "$st/libliter_llm_ffi.a" > "$dir/liter-llm_cgo_link.go"
EOF
chmod +x "$W/bin/go" "$W/bin/curl" "$FAKE_SETUP"

case $(uname -m) in x86_64 | amd64) arch=x86_64 ;; *) arch=aarch64 ;; esac
plat=linux-$arch

# gen <seed> <stream> <lo> <hi>: a number in [lo, hi], the same for the same seed and stream.
gen() {
	awk -v s="$1" -v k="$2" -v lo="$3" -v hi="$4" 'BEGIN { srand(s * 1009 + k); print int(lo + rand() * (hi - lo + 1)) }'
}

# mktree <dir>: a tree with the files of the commit under test.
mktree() {
	mkdir -p "$1/scripts" "$1/$PKG"
	cp -p "$sut/Makefile" "$1/"
	cp -p "$sut"/scripts/liter-llm-native.* "$1/scripts/"
	[ ! -f "$sut/scripts/lockrun.go" ] || cp -p "$sut/scripts/lockrun.go" "$1/scripts/"
	awk -v pkg="$PKG" '/^liter-llm-native:/ { f = 1; next } f && /^\t/ { sub(/^\t/, ""); gsub(/\$\(LITER_LLM_PKG\)/, pkg); print; next } f { exit }' "$1/Makefile" > "$1/recipe.sh"
}

# newcell <dir>: the folders and the environment of one repeat.
newcell() {
	mkdir -p "$1/store" "$1/tmp" "$1/modcache"
	: > "$1/calls.log"
	: > "$1/chunks"
	FAKE_DIR=$1
	FAKE_MODCACHE=$1/modcache
	XDG_CACHE_HOME=$1/store
	LITER_LLM_STORE=$1/store
	TMPDIR=$1/tmp
	export FAKE_DIR FAKE_MODCACHE XDG_CACHE_HOME LITER_LLM_STORE TMPDIR
}

# target <tree> <seconds>: the recipe of the Makefile target, in the tree, with the stubs first on the PATH.
target() {
	(cd "$1" && PATH=$W/bin:$PATH FAKE_PINS=$1/scripts/liter-llm-native.sha256 "$timeout_bin" --foreground "$2" sh -e "$1/recipe.sh") > "$1.out" 2>&1 < /dev/null
}

# link_tree <tree>: 25 reads of the archive that the link file names. Each read must equal the reference.
link_tree() {
	f=$1/$PKG/liter-llm_cgo_link.go
	[ -f "$f" ] || return 1
	p=$(sed -n 's|^// ||p' "$f")
	n=0
	bad=0
	while [ $n -lt 25 ]; do
		cmp -s "$FAKE_REF" "$p" || bad=$((bad + 1))
		n=$((n + 1))
		sleep 0.04
	done
	[ "$bad" -eq 0 ]
}

# run_link <tree> <seconds>: the target, then the link; the result goes to <tree>.rc.
run_link() {
	target "$1" "$2" && link_tree "$1"
	echo $? > "$1.rc"
}

inv() {
	echo "INVALID $1 setup-runs=$(setups "$d") chunks=$(wc -l < "$d/chunks")"
}

setups() {
	grep -c '^run$' "$1/calls.log" || true
}

# wait_chunks <cell> <n>: wait until the stub setup tool has written n chunks of the archive; return 1 after 20 seconds.
wait_chunks() {
	n=0
	while [ "$(wc -l < "$1/chunks")" -lt "$2" ]; do
		sleep 0.01
		n=$((n + 1))
		[ $n -lt 2000 ] || return 1
	done
}

rcs_ok() {
	for f in "$@"; do
		[ "$(cat "$f" 2> /dev/null || echo 99)" = 0 ] || return 1
	done
}

six_runs() {
	k=1
	while [ $k -le 6 ]; do
		mktree "$1/r$k"
		run_link "$1/r$k" 120 &
		k=$((k + 1))
	done
	wait
	rcs_ok "$1"/r?.rc
}

# Each cell returns 0 green, 1 red, 2 invalid (the instrument did not do what the cell needs).
cell_single() {
	mktree "$1/a"
	run_link "$1/a" 120
	rcs_ok "$1/a.rc"
}

cell_pair() {
	mktree "$1/a"
	mktree "$1/b"
	run_link "$1/a" 120 &
	n=0
	while [ $n -lt 100 ]; do
		[ -z "$(find "$1/store" -name libliter_llm_ffi.a 2> /dev/null | head -n 1)" ] || break
		sleep 0.05
		n=$((n + 1))
	done
	sleep "0.$(gen "$2" 1 0 3)"
	run_link "$1/b" 120 &
	wait
	rcs_ok "$1/a.rc" "$1/b.rc"
}

cell_probe() {
	mktree "$1/c"
	mktree "$1/d"
	target "$1/c" 120 && target "$1/d" 120 || { inv probe-setup; return 2; }
	run_link "$1/c" 120 &
	loops=$(gen "$2" 2 6 9)
	k=0
	dbad=0
	while [ $k -lt "$loops" ]; do
		target "$1/d" 60 || dbad=1
		k=$((k + 1))
	done
	wait
	[ "$dbad" -eq 0 ] && rcs_ok "$1/c.rc"
}

# kill_group <tree> <chunks>: start a builder, kill its whole process group after <chunks> chunks of the archive. Return 2 when the kill did not land mid-build.
kill_group() {
	target "$1" 120 &
	pk=$!
	if ! wait_chunks "$(dirname "$1")" "$2"; then
		kill_tree "$pk"
		wait "$pk" 2> /dev/null
		inv kill-no-chunks; return 2
	fi
	alive=0
	kill -0 "$pk" 2> /dev/null && alive=1
	kill_tree "$pk"
	wait "$pk" 2> /dev/null
	# The kill landed mid-build only when the builder was alive and the archive was not whole.
	[ "$alive" = 1 ] && [ "$(wc -l < "$(dirname "$1")/chunks")" -lt 16 ] && return 0
	inv kill-too-late
	return 2
}

cell_killrace() {
	mktree "$1/k"
	kill_group "$1/k" "$(gen "$2" 3 2 10)" || { inv killrace-kill; return 2; }
	six_runs "$1"
}

cell_twodead() {
	mktree "$1/k"
	mktree "$1/k2"
	kill_group "$1/k" "$(gen "$2" 3 2 10)" || { inv twodead-first-kill; return 2; }
	target "$1/k2" 120 &
	pk=$!
	n=0
	while [ "$(setups "$1")" -lt 2 ] && [ $n -lt 1000 ]; do
		sleep 0.01
		n=$((n + 1))
	done
	[ "$(setups "$1")" -ge 2 ] || { kill_tree "$pk"; wait "$pk" 2> /dev/null; inv twodead-second-never-started; return 2; }
	sleep 0.1
	kill_tree "$pk"
	wait "$pk" 2> /dev/null
	mktree "$1/r"
	run_link "$1/r" 60
	rcs_ok "$1/r.rc"
}

# dead_pid <seed>: a pid that no process holds.
dead_pid() {
	p=$(gen "$1" 4 100000 4000000)
	while kill -0 "$p" 2> /dev/null; do p=$((p + 1)); done
	echo "$p"
}

cell_pidreuse() {
	b=$1/store/2.8.1-$plat.build
	dp=$(dead_pid "$2")
	mkdir -p "$b/home" "$b/shim" "$b.takeover.$dp"
	echo "$dp" > "$b/pid"
	mktree "$1/a"
	run_link "$1/a" 25
	rcs_ok "$1/a.rc"
}

cell_nopid() {
	mkdir -p "$1/store/2.8.1-$plat.build"
	mktree "$1/a"
	run_link "$1/a" 25
	rcs_ok "$1/a.rc"
}

cell_killheld() {
	mktree "$1/k"
	target "$1/k" 120 &
	pk=$!
	if ! wait_chunks "$1" "$(gen "$2" 3 2 10)"; then
		kill_tree "$pk"
		wait "$pk" 2> /dev/null
		inv killheld-no-chunks; return 2
	fi
	spid=$(ls "$1"/setup.pid.* | head -n 1 | sed 's|.*setup.pid.||')
	keep=$(descend "$spid")
	for p in $(descend "$pk"); do
		case " $(echo $keep) " in *" $p "*) ;; *) kill -9 "$p" 2> /dev/null ;; esac
	done
	wait "$pk" 2> /dev/null
	kill -0 "$spid" 2> /dev/null || { inv killheld-orphan-gone; return 2; }
	six_runs "$1"
	rc=$?
	n=0
	while kill -0 "$spid" 2> /dev/null && [ $n -lt 300 ]; do
		sleep 0.1
		n=$((n + 1))
	done
	return $rc
}

echo "SUT label=$label dir=$sut repeats=$reps"
red_cells=0
for cell in ${CELLS:-single pair probe killrace twodead pidreuse nopid killheld}; do
	red=0
	invalid=0
	i=1
	while [ "$i" -le "$reps" ]; do
		d=$W/$cell-$i
		newcell "$d"
		"cell_$cell" "$d" "$i" > "$d.log" 2>&1
		rc=$?
		case $rc in
		0) res=green ;;
		2) res=invalid; invalid=$((invalid + 1)) ;;
		*) res=red; red=$((red + 1)) ;;
		esac
		echo "CELL sut=$label cell=$cell repeat=$i result=$res setup-runs=$(setups "$d")"
		# Keep the per-repeat outputs of a red repeat, small, then remove the tree.
		[ "$res" = green ] || { sed "s|^|  log: |" "$d.log"; cat "$d"/*.out "$d"/*/*.out 2> /dev/null | tail -n 5 | sed "s|^|  out: |"; }
		case $d in
		"$W"/*) rm -rf "$d" ;;
		esac
		i=$((i + 1))
	done
	[ "$red" -eq 0 ] || red_cells=$((red_cells + 1))
	echo "COUNT sut=$label cell=$cell red=$red/$reps invalid=$invalid"
done
echo "ACCEPT sut=$label red-cells=$red_cells"
