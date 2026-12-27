#!/bin/sh
# Run site/install.sh against a release in a local folder, into a new prefix.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
installer=$here/../site/install.sh
status=0
dir=$(mktemp -d)
dir=$(cd "$dir" && pwd -P)
mkdir "$dir/home"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
*) arch=arm64 ;;
esac

# release <folder> <marker> <file>...: a release folder with one archive of those files and its checksums.
release() {
	rel=$dir/$1
	marker=$2
	shift 2
	mkdir -p "$rel/files"
	for name in "$@"; do
		printf '%s of %s\n' "$name" "$marker" > "$rel/files/$name"
	done
	archive=beehest_1.0.0_${os}_${arch}.tar.gz
	tar -czf "$rel/$archive" -C "$rel/files" "$@"
	(cd "$rel" && if command -v sha256sum >/dev/null 2>&1; then sha256sum "$archive"; else shasum -a 256 "$archive"; fi > checksums.txt)
}
release one first beehest LICENSE THIRD_PARTY_NOTICES
release two second beehest LICENSE THIRD_PARTY_NOTICES
release old third beehest LICENSE

# expect <name> <want rc> <release> <prefix> <text the output must hold, or nothing>
expect() {
	rc=0
	HOME=$dir/home BEEHEST_NO_MODIFY_PATH=1 BEEHEST_INSTALL_DIR="$dir/$4/bin" BEEHEST_DOWNLOAD_BASE="file://$dir/$3" \
		sh "$installer" > "$dir/log" 2>&1 || rc=$?
	if [ "$rc" -ne "$2" ] || { [ -n "$5" ] && ! grep -Fq -- "$5" "$dir/log"; }; then
		echo "FAIL $1: rc=$rc, want $2, output must hold '$5'"
		cat "$dir/log"
		status=1
	else
		echo "ok   $1"
	fi
}
# same <file of the prefix> <release>: the installed file is the one of that release.
same() {
	cmp -s "$dir/$1" "$dir/$2/files/${1##*/}" || { echo "FAIL $1 is not the file of release $2"; status=1; }
}
# no_partial <prefix>: the installer left no half-written file.
no_partial() {
	[ -z "$(find "$dir/$1" -name '.*' -type f)" ] || { echo "FAIL $1 holds a half-written file"; status=1; }
}
notes=share/licenses/beehest

expect install 0 one p "$dir/p/$notes"
for file in bin/beehest "$notes/LICENSE" "$notes/THIRD_PARTY_NOTICES"; do same "p/$file" one; done
expect second-run 0 one p ''
for file in bin/beehest "$notes/LICENSE" "$notes/THIRD_PARTY_NOTICES"; do same "p/$file" one; done
expect upgrade 0 two p ''
for file in bin/beehest "$notes/LICENSE" "$notes/THIRD_PARTY_NOTICES"; do same "p/$file" two; done
no_partial p

# A release before the notices file still installs, and the output says what it does not hold.
expect old-release 0 old q 'holds no THIRD_PARTY_NOTICES file'
same q/bin/beehest old
same "q/$notes/LICENSE" old
[ ! -e "$dir/q/$notes/THIRD_PARTY_NOTICES" ] || { echo "FAIL a notices file appeared from nowhere"; status=1; }

# A trailing slash in the folder gives the same prefix.
rc=0
HOME=$dir/home BEEHEST_NO_MODIFY_PATH=1 BEEHEST_INSTALL_DIR="$dir/slash/bin/" BEEHEST_DOWNLOAD_BASE="file://$dir/one" sh "$installer" > "$dir/log" 2>&1 || rc=$?
[ "$rc" = 0 ] && [ -f "$dir/slash/$notes/THIRD_PARTY_NOTICES" ] || { echo "FAIL trailing-slash: rc=$rc"; cat "$dir/log"; status=1; }

# A share folder that cannot be made: the installed program stays as it is.
expect first 0 one r ''
rm "$dir/r/$notes/LICENSE" "$dir/r/$notes/THIRD_PARTY_NOTICES"
rmdir "$dir/r/$notes" "$dir/r/share/licenses" "$dir/r/share"
: > "$dir/r/share"
expect share-not-writable 1 two r "Cannot create $dir/r/$notes"
same r/bin/beehest one
no_partial r

# A folder where a notices file goes is refused before anything changes.
expect before-folder 0 one s ''
rm "$dir/s/$notes/THIRD_PARTY_NOTICES"
mkdir "$dir/s/$notes/THIRD_PARTY_NOTICES"
expect notices-is-a-folder 1 two s "$dir/s/$notes/THIRD_PARTY_NOTICES is a folder"
same s/bin/beehest one

exit $status
