#!/bin/sh
# Make the liter-llm native library available to this tree, and write the machine-local link file into the package.
#   scripts/liter-llm-native.sh <package folder>      run `make liter-llm-native`
#
# The setup tool of liter-llm v2.8.1 writes the archive in place (O_TRUNC), and it copies the archive into the folder "static" on every run. A tree that
# links the archive reads a half-written file while any tree runs setup. So no tree runs setup against a folder that another tree links.
#
# The store holds one finished build for each version and platform. The first run makes the build folder, <version>-<platform>.build, with mkdir, and runs setup
# in it. A run that finds the folder waits for the symlink. When the build ends, the script publishes it with one symlink, <version>-<platform>, that `ln -s`
# creates only when no symlink exists. A reader finds the symlink or finds nothing, and the folder behind the symlink is complete and never written again.
# Each tree copies the link file of the published build into its package. The link file names the folder of the build, so the link reads the published archive.
# A run that dies leaves its build folder. The next run sees that the process of the owner is gone, takes the token <name>.takeover.<pid> with mkdir, moves the
# folder aside (<name>.gone.<pid>), and builds again. The token lets one run move the folder of one dead owner. Nothing deletes a folder that was moved aside,
# or a token. A store holds one such folder and one token for each build that died or failed, and none for a build that lost a race.
#
# The store must lie outside the working directory, the temp folder and the module cache: the Go tool scans every archive in #cgo LDFLAGS that lies in
# one of them, and it refuses the .llvmbc section of this archive. LITER_LLM_STORE sets another store, as an absolute path.
#
# A script checks the published sum of the archive against the sum pinned in scripts/liter-llm-native.sha256 before a build, because only a build downloads.
# The setup tool checks the archive against the .sha256 file of the same release. So a release that is replaced after the pin is refused.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
pkg=${1:?usage: liter-llm-native.sh <package folder>}
pins=$root/scripts/liter-llm-native.sha256
setup_pkg=github.com/xberg-io/liter-llm/packages/go/v2
shim=liter-llm_cgo_link.go
version=$(cd "$root" && go list -m -f '{{.Version}}' "$setup_pkg")
version=${version#v}

case $(uname -s) in
Darwin) os=macos cache=${HOME}/Library/Caches ;;
Linux) os=linux cache=${XDG_CACHE_HOME:-$HOME/.cache} ;;
*) echo "liter-llm-native: no native archive is pinned for $(uname -s)"; exit 1 ;;
esac

case $(uname -m) in
x86_64 | amd64) arch=x86_64 ;;
arm64 | aarch64) if [ "$os" = macos ]; then arch=arm64; else arch=aarch64; fi ;;
*) echo "liter-llm-native: no native archive is pinned for $(uname -m)"; exit 1 ;;
esac

platform=$os-$arch
if [ "$os" = linux ]; then
	if [ -e /etc/alpine-release ] || ls /lib/ld-musl-*.so.1 >/dev/null 2>&1 || ldd --version 2>&1 | grep -qi musl; then
		platform=$platform-musl
	fi
fi

# refuse_inside <store> <folder>: stop when the store is the folder or lies inside it. The folder is read as written and as the file system resolves it.
refuse_inside() {
	for f in "$2" "$(cd "$2" 2>/dev/null && pwd -P || echo "$2")"; do
		[ -n "$f" ] || continue
		case $1/ in
		"${f%/}"/*) echo "liter-llm-native: the store $1 is inside $2, and the Go tool scans an archive there. Set LITER_LLM_STORE to an absolute folder outside it."; exit 1 ;;
		esac
	done
}

check_store() {
	for scanned in "$root" "$PWD" "${TMPDIR:-/tmp}" "$gomodcache"; do
		[ -n "$scanned" ] || continue
		refuse_inside "$1" "$scanned"
	done
}

gomodcache=$(cd "$root" && go env GOMODCACHE)
store=${LITER_LLM_STORE:-$cache/beehest/liter-llm}
case $store in
/*) ;;
*) echo "liter-llm-native: LITER_LLM_STORE must be an absolute path, not $store"; exit 1 ;;
esac
check_store "$store"
mkdir -p "$store"
check_store "$(cd "$store" && pwd -P)"

published=$store/$version-$platform
if [ ! -e "$published/shim/$shim" ]; then
	asset=liter-llm-go-v$version-$platform.tar.gz
	pinned=$(awk -v a="$asset" '$2 == a { print $1 }' "$pins")
	[ -n "$pinned" ] || { echo "liter-llm-native: $pins has no sum for $asset. Pin the sum of the release asset."; exit 1; }

	base=${LITER_LLM_GO_NATIVE_BASE_URL:-https://github.com/xberg-io/liter-llm/releases/download/v$version}
	sum=$(curl -fsSL --retry 3 "$base/$asset.sha256" | awk '{ print $1; exit }')
	if [ "$sum" != "$pinned" ]; then
		echo "liter-llm-native: the release publishes $sum for $asset, but $pins pins $pinned"
		exit 1
	fi

	# One builder at a time. mkdir creates the build folder only for the first caller, and that caller owns it. The others wait for the symlink.
	# A build folder whose builder is gone and that has no published symlink is moved aside, and one caller starts a new build.
	build=$published.build
	waited=0
	while [ ! -e "$published/shim/$shim" ]; do
		if mkdir "$build" 2>/dev/null; then
			echo $$ > "$build/pid"
			# The setup tool finds its cache from the home folder (HOME on macOS, XDG_CACHE_HOME on Linux). The Go tool keeps its own caches in the real home folder.
			gocache=$(cd "$root" && go env GOCACHE)
			pkgname=$(cd "$root/$pkg" && go list -f '{{.Name}}')
			mkdir "$build/home" "$build/shim"
			printf 'package %s\n' "$pkgname" > "$build/shim/stub.go"
			(cd "$root" && go build -o "$build/setup" "$setup_pkg/cmd/setup")
			(cd "$root" && HOME=$build/home XDG_CACHE_HOME=$build/home/.cache GOCACHE=$gocache GOMODCACHE=$gomodcache "$build/setup" -link static -dir "$build/shim")
			[ -e "$build/shim/$shim" ] || { echo "liter-llm-native: the setup tool wrote no $shim"; exit 1; }
			# The symlink is the publication. It names the build by a relative path. The flag -n makes ln treat an existing symlink as a file, so ln fails and never writes inside the published build.
			ln -s -n "$(basename "$build")" "$published" 2>/dev/null || [ -e "$published/shim/$shim" ]
			break
		fi
		owner=$(cat "$build/pid" 2>/dev/null || true)
		if [ -n "$owner" ] && ! kill -0 "$owner" 2>/dev/null; then
			# The builder ended. It publishes before it ends, so the symlink is read after the check of the process. A published build is not moved.
			[ -e "$published/shim/$shim" ] && continue
			# One run moves the folder of a dead owner: mkdir makes the token of that owner only once. A run that read the owner too late finds the token and waits,
			# so it never moves the new build folder of the run that took over.
			if mkdir "$build.takeover.$owner" 2>/dev/null; then
				mv "$build" "$build.gone.$owner" 2>/dev/null || true
				continue
			fi
		fi
		waited=$((waited + 1))
		[ "$waited" -le 900 ] || { echo "liter-llm-native: another run has built in $build for 15 minutes. Move that folder away and run again."; exit 1; }
		sleep 1
	done
fi

cp "$published/shim/$shim" "$root/$pkg/$shim"
echo "liter-llm-native: $root/$pkg/$shim links $(cd "$published" && pwd -P)"
