#!/bin/sh
# Make the liter-llm native library available to this tree, and write the machine-local link file into the package.
#   scripts/liter-llm-native.sh <package folder>      run `make liter-llm-native`
#
# The setup tool of liter-llm v2.8.1 writes the archive in place (O_TRUNC), and it copies the archive into the folder "static" on every run. A tree that
# links the archive reads a half-written file while any tree runs setup. So no tree runs setup against a folder that another tree links.
#
# The store holds one finished build for each version and platform. A run that finds no published build takes an exclusive flock on <version>-<platform>.lock
# through scripts/lockrun.go, and runs this script again under the lock. LITER_LLM_LOCK_WAIT sets the wait in seconds, 900 by default. The kernel frees the lock when the last process that holds it ends, however it ends,
# so a dead builder never blocks a later run. Under the lock the run removes any unpublished build folder, builds in <version>-<platform>.build, and publishes
# it with one symlink, <version>-<platform>. A reader finds the symlink or finds nothing, and the folder behind the symlink is complete and never written again.
# Each tree copies the link file of the published build into its package. The link file names the folder of the build, so the link reads the published archive.
#
# The platform is the operating system of uname -s and the processor of go env GOARCH, because the setup tool and the link take the processor of Go.
# uname -m can name another one, as with an amd64 Go on an arm64 Mac.
#
# The store must lie outside the working directory, the temp folder and the module cache: the Go tool scans every archive in #cgo LDFLAGS that lies in
# one of them, and it refuses the .llvmbc section of this archive. LITER_LLM_STORE sets another store, as an absolute path.
#
# Every run checks the published sum of the archive against the sum pinned in scripts/liter-llm-native.sha256, so a run needs the network, with a published build or without one.
# A run that takes the lock fetches the sum twice, before the lock and again under it. Only a build fetches the archive, once.
# The setup tool takes no local archive. A build checks the sum of the bytes it got against the pin, and unpacks them into the cache folder of the setup tool, which then finds the library.
# The script gives the tool no address to download from, so a tool that does not find the library fails. A release that is replaced after the first check stops the build.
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

goarch=$(cd "$root" && go env GOARCH)
case $goarch in
amd64) arch=x86_64 ;;
arm64) if [ "$os" = macos ]; then arch=arm64; else arch=aarch64; fi ;;
*) echo "liter-llm-native: no native archive is pinned for $goarch"; exit 1 ;;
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
asset=liter-llm-go-v$version-$platform.tar.gz
pinned=$(awk -v a="$asset" '$2 == a { print $1 }' "$pins")
[ -n "$pinned" ] || { echo "liter-llm-native: $pins has no sum for $asset. Pin the sum of the release asset."; exit 1; }

# Every run checks the published sum against the pin, with a published build or without one. A release that is replaced after the pin stops the run before the link file is copied.
base=${LITER_LLM_GO_NATIVE_BASE_URL:-https://github.com/xberg-io/liter-llm/releases/download/v$version}
page=$(curl -fsSL --retry 3 "$base/$asset.sha256") || { echo "liter-llm-native: the fetch of $base/$asset.sha256 failed. The run needs the network to check the pin."; exit 1; }
sum=$(printf '%s\n' "$page" | awk '{ print $1; exit }')
if [ "$sum" != "$pinned" ]; then
	echo "liter-llm-native: the release publishes $sum for $asset, but $pins pins $pinned"
	exit 1
fi

if [ ! -e "$published/shim/$shim" ]; then
	# One builder at a time, by a kernel lock. The helper holds an exclusive flock on <published>.lock and runs this script again with LITER_LLM_LOCKED set.
	# The script builds the helper and runs the binary, because go run reports every failure of its command as exit code 1 and hides the code 75 of a wait that ends.
	build=$published.build
	if [ -z "${LITER_LLM_LOCKED:-}" ]; then
		helper=$(mktemp -d "$store/lockrun.XXXXXX")
		trap 'rm -rf "${helper:?}"' EXIT
		(cd "$root" && go build -o "$helper/lockrun" scripts/lockrun.go)
		held=0
		LITER_LLM_LOCKED=1 "$helper/lockrun" -wait "${LITER_LLM_LOCK_WAIT:-900}" "$published.lock" -- sh "$0" "$pkg" || held=$?
		case $held in
		0) ;;
		75) echo "liter-llm-native: another run holds $published.lock, and no build was published within ${LITER_LLM_LOCK_WAIT:-900} seconds."; exit 1 ;;
		*) echo "liter-llm-native: the build under $published.lock failed with code $held."; exit 1 ;;
		esac
	else
		# The lock is held. A symlink at $published whose link file is gone is a damaged publication, so it is unlinked before its folder goes. A folder at $build
		# belongs to a builder that ended without publishing, so it is removed.
		rm -f "${published:?}"
		rm -rf "${build:?}"
		mkdir "$build"
		# The setup tool finds its cache from the home folder (HOME on macOS, XDG_CACHE_HOME on Linux). The Go tool keeps its own caches in the real home folder.
		gocache=$(cd "$root" && go env GOCACHE)
		pkgname=$(cd "$root/$pkg" && go list -f '{{.Name}}')
		mkdir "$build/home" "$build/shim"
		# The setup tool reads its cache folder as <user cache>/liter-llm/go/<version>/<platform>, and it downloads only when the library is not there.
		if [ "$os" = macos ]; then nativecache=$build/home/Library/Caches; else nativecache=$build/home/.cache; fi
		nativedir=$nativecache/liter-llm/go/$version/$platform
		mkdir -p "$nativedir" "$build/unpack"
		curl -fsSL --retry 3 -o "$build/$asset" "$base/$asset" || { echo "liter-llm-native: the fetch of $base/$asset failed."; exit 1; }
		if command -v sha256sum >/dev/null 2>&1; then got=$(sha256sum "$build/$asset" | awk '{ print $1 }'); else got=$(shasum -a 256 "$build/$asset" | awk '{ print $1 }'); fi
		if [ "$got" != "$pinned" ]; then
			echo "liter-llm-native: the archive $asset sums to $got, but $pins pins $pinned"
			exit 1
		fi
		tar --no-same-owner -xzf "$build/$asset" -C "$build/unpack" || { echo "liter-llm-native: $asset does not unpack"; exit 1; }
		# The setup tool flattens the entries of the archive into the cache folder, and so does this.
		# find reports a failed command only for the form with +, so a copy that fails stops the build.
		find "$build/unpack" -type f -exec sh -c 'to=$1; shift; cp -p -- "$@" "$to"' sh "$nativedir/" {} +
		rm -rf "${build:?}/unpack" "${build:?}/$asset"
		[ -e "$nativedir/libliter_llm_ffi.a" ] || { echo "liter-llm-native: $asset holds no libliter_llm_ffi.a, so the setup tool would download it again"; exit 1; }
		printf 'package %s\n' "$pkgname" > "$build/shim/stub.go"
		(cd "$root" && go build -o "$build/setup" "$setup_pkg/cmd/setup")
		# The tool downloads from this address when it finds no library. Go refuses the scheme, so no server can answer.
		offline=none://the-script-unpacked-the-library
		(cd "$root" && HOME=$build/home XDG_CACHE_HOME=$build/home/.cache GOCACHE=$gocache GOMODCACHE=$gomodcache LITER_LLM_GO_NATIVE_BASE_URL=$offline "$build/setup" -link static -dir "$build/shim") || {
			failed=$?
			echo "liter-llm-native: the setup tool failed. The script unpacked the $platform library for it and gave it no address to download from."
			echo "liter-llm-native: if the error above names $offline, the tool looked for another library: it uses another cache folder or platform name than the script. go env GOARCH says $goarch."
			exit "$failed"
		}
		[ -e "$build/shim/$shim" ] || { echo "liter-llm-native: the setup tool wrote no $shim"; exit 1; }
		# The symlink is the publication. It names the build by a relative path.
		ln -s -n "$(basename "$build")" "$published"
		exit 0
	fi
fi

cp "$published/shim/$shim" "$root/$pkg/$shim"
echo "liter-llm-native: $root/$pkg/$shim links $(cd "$published" && pwd -P)"
