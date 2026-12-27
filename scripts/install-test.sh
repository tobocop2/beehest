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
release bare fourth beehest

# stub <folder> <program> <case pattern>: a program that fails when its arguments match, and else is the real one.
stub() {
	mkdir -p "$dir/$1"
	printf '#!/bin/sh\ncase "$*" in %s) echo "stub: %s fails" >&2; exit 1 ;; esac\nexec %s "$@"\n' "$3" "$2" "$(command -v "$2")" > "$dir/$1/$2"
	chmod 755 "$dir/$1/$2"
}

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

# mode <file of the prefix>: the file can be read by each user.
mode() {
	case "$(ls -l "$dir/$1")" in
	-rw-r--r--*) ;;
	*) echo "FAIL $1 does not have the mode 644"; status=1 ;;
	esac
}

umask 077
expect install 0 one p "installed $dir/p/bin/beehest, with LICENSE and THIRD_PARTY_NOTICES in $dir/p/$notes"
mode "p/$notes/LICENSE"
mode "p/$notes/THIRD_PARTY_NOTICES"
umask 022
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
# A release with no licence file installs, and the last line names none.
expect bare-release 0 bare b "installed $dir/b/bin/beehest"
! grep -q 'installed .*, with ' "$dir/log" || { echo "FAIL the last line names files that the release does not hold"; status=1; }

# A trailing slash in the folder gives the same prefix.
rc=0
HOME=$dir/home BEEHEST_NO_MODIFY_PATH=1 BEEHEST_INSTALL_DIR="$dir/slash/bin/" BEEHEST_DOWNLOAD_BASE="file://$dir/one" sh "$installer" > "$dir/log" 2>&1 || rc=$?
[ "$rc" = 0 ] && [ -f "$dir/slash/$notes/THIRD_PARTY_NOTICES" ] || { echo "FAIL trailing-slash: rc=$rc"; cat "$dir/log"; status=1; }

# A trailing "/." gives the same prefix too.
rc=0
HOME=$dir/home BEEHEST_NO_MODIFY_PATH=1 BEEHEST_INSTALL_DIR="$dir/dot/bin/./" BEEHEST_DOWNLOAD_BASE="file://$dir/one" sh "$installer" > "$dir/log" 2>&1 || rc=$?
[ "$rc" = 0 ] && [ -f "$dir/dot/$notes/THIRD_PARTY_NOTICES" ] || { echo "FAIL trailing-dot: rc=$rc"; cat "$dir/log"; status=1; }

path=$PATH
# A licence file that does not unpack in full, as on a full disk, stops the script before it changes anything.
expect before-unpack 0 one u ''
stub no-space tar '*-x*THIRD_PARTY_NOTICES*'
PATH=$dir/no-space:$path
expect unpack-fails 1 two u 'Cannot unpack THIRD_PARTY_NOTICES'
PATH=$path
for file in bin/beehest "$notes/LICENSE" "$notes/THIRD_PARTY_NOTICES"; do same "u/$file" one; done

# A program that cannot be copied leaves the installed licence files too, and no temporary file.
expect before-copy 0 one c ''
stub no-copy cp '*/.beehest.*'
PATH=$dir/no-copy:$path
expect copy-fails 1 two c 'stub: cp fails'
PATH=$path
for file in bin/beehest "$notes/LICENSE" "$notes/THIRD_PARTY_NOTICES"; do same "c/$file" one; done
no_partial c

# A temporary file that cannot be removed does not keep the download folder.
mkdir "$dir/tmp"
stub no-remove rm '*/share/licenses/beehest/.LICENSE.*'
PATH=$dir/no-remove:$path
TMPDIR=$dir/tmp expect remove-fails 0 one v ''
PATH=$path
[ -z "$(ls "$dir/tmp")" ] || { echo "FAIL the download folder stays behind"; status=1; }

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
