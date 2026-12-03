#!/bin/sh
# Check the checksum of the liter-llm native archive of this platform against the sum pinned in scripts/liter-llm-native.sha256.
# The setup tool of liter-llm checks the archive against the .sha256 file of the same release. This script checks that file against the pinned sum.
# So a release that is replaced after the pin is refused, and the pinned sum and the archive are the same.
# The check runs only when the cache holds no library yet, because only then does the setup tool download. Run `make liter-llm-native`.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
pins=$root/scripts/liter-llm-native.sha256
version=$(cd "$root" && go list -m -f '{{.Version}}' github.com/xberg-io/liter-llm/packages/go/v2)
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

if [ -e "$cache/liter-llm/go/$version/$platform/libliter_llm_ffi.a" ]; then
	exit 0
fi

asset=liter-llm-go-v$version-$platform.tar.gz
pinned=$(awk -v a="$asset" '$2 == a { print $1 }' "$pins")
[ -n "$pinned" ] || { echo "liter-llm-native: $pins has no sum for $asset. Pin the sum of the release asset."; exit 1; }

base=${LITER_LLM_GO_NATIVE_BASE_URL:-https://github.com/xberg-io/liter-llm/releases/download/v$version}
published=$(curl -fsSL --retry 3 "$base/$asset.sha256" | awk '{ print $1; exit }')
if [ "$published" != "$pinned" ]; then
	echo "liter-llm-native: the release publishes $published for $asset, but $pins pins $pinned"
	exit 1
fi
