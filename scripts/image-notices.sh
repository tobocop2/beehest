#!/bin/sh
# Write the list of the Alpine packages of the release image and the licence texts for them. The Dockerfile runs it after "apk add",
# so the list comes from the package database of the image that ships.
#
# Usage: image-notices.sh <apk database> <folder of the licence texts> <file to write>.
# It fails on a package record with a missing field, on a licence identifier with no text and on a text that does not match SHA256SUMS.
set -eu
export LC_ALL=C

db=${1:?usage: image-notices.sh <apk database> <texts folder> <file>}
texts=${2:?usage: image-notices.sh <apk database> <texts folder> <file>}
out=${3:?usage: image-notices.sh <apk database> <texts folder> <file>}

fail() {
	echo "image-notices: $1" >&2
	exit 1
}

[ -s "$db" ] || fail "no package database at $db: give the path of the file \"installed\" of apk"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

(
	cd "$texts" || exit 1
	for text in *.txt; do
		grep -q "^[0-9a-f]*  $text\$" SHA256SUMS || fail "scripts/licences/$text has no line in SHA256SUMS: add its checksum"
	done
	if command -v sha256sum >/dev/null 2>&1; then sha256sum -c SHA256SUMS; else shasum -a 256 -c SHA256SUMS; fi > "$work/sums" 2>&1 ||
		{ cat "$work/sums" >&2; fail "scripts/licences does not match SHA256SUMS: restore the text from the SPDX licence list"; }
)

# A record of the database is a block of "<letter>:<value>" lines that ends at a blank line. P is the name, V the version, L the
# licence, o the source package and c the commit of its build recipe. One line for each package: name|version|licence|origin|commit.
awk '
	function record() {
		if (name == "" && version == "" && licence == "" && origin == "" && commit == "") return
		missing = ""
		if (name == "") missing = "name"
		else if (version == "") missing = "version"
		else if (licence == "") missing = "licence"
		else if (origin == "") missing = "source package"
		else if (commit == "") missing = "recipe commit"
		if (missing != "") {
			print "image-notices: the " (name == "" ? "record before line " NR : "package " name) " has no " missing " in the database: see what the base image installs" > "/dev/stderr"
			failed = 1
			exit 1
		}
		print name "|" version "|" licence "|" origin "|" commit
		name = version = licence = origin = commit = ""
	}
	/^P:/ { name = substr($0, 3) }
	/^V:/ { version = substr($0, 3) }
	/^L:/ { licence = substr($0, 3) }
	/^o:/ { origin = substr($0, 3) }
	/^c:/ { commit = substr($0, 3) }
	/^$/ { record() }
	END { if (!failed) record(); if (failed) exit 1 }
' "$db" > "$work/packages"
[ -s "$work/packages" ] || fail "the database $db lists no package"
sort -t'|' -k1,1 "$work/packages" > "$work/sorted"

# The identifiers of each licence expression, without the operators and the brackets.
: > "$work/ids"
while IFS='|' read -r name version licence origin commit; do
	for id in $(printf '%s\n' "$licence" | tr '()' '  '); do
		case "$id" in
		AND | OR | WITH) continue ;;
		esac
		[ -f "$texts/$id.txt" ] ||
			fail "the package $name names the licence $id, and scripts/licences has no $id.txt: add the text of the SPDX licence list and its checksum"
		printf '%s\n' "$id" >> "$work/ids"
	done
done < "$work/sorted"

{
	echo "The image holds the Alpine Linux packages below, as its package database lists them."
	echo "Each row gives the package, its version, the licence that the database states, the source package and its build recipe."
	echo "The recipe is in the folder main/<source package> or community/<source package> of the tree at the address of the row."
	echo "Where the package is built from a source archive, the recipe names it. After the rows are the texts of the SPDX licence list for the identifiers in the rows."
	echo "They are not the copyright notices of the packages."
	printf '\n'
	while IFS='|' read -r name version licence origin commit; do
		printf '%s %s | %s | %s | https://git.alpinelinux.org/aports/tree/?id=%s\n' "$name" "$version" "$licence" "$origin" "$commit"
	done < "$work/sorted"
	sort -u "$work/ids" | while IFS= read -r id; do
		printf '\n================================================================================\nLicence text: %s\n================================================================================\n\n' "$id"
		cat "$texts/$id.txt"
	done
} > "$work/out"

mkdir -p "$(dirname "$out")"
cp "$work/out" "$out"
chmod 644 "$out"
