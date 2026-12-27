#!/bin/sh
# Write or check THIRD_PARTY_NOTICES: the licence and notice texts of what is linked into a released beehest.
#
# Usage: notices.sh write|check. Run it in the root of the module. It needs go and go-licenses.
#
# go-licenses refuses a library whose licence is not on the allowed list. It reads one licence file for each library, so this script
# collects the texts itself: each licence and notice file from the folder of a linked package up to the root of its module, the two files
# of the Go distribution, and each header block of a compiled file that holds a licence phrase (notices-headers.awk). The same program
# holds each licence line of a compiled file to the table licences/lines.tsv and adds the texts that those lines call for. It fails on a
# line with no row. "check" fails when the file of the repository differs.
set -eu
export LC_ALL=C CGO_ENABLED=0

mode=${1:-}
case "$mode" in
write | check) ;;
*) echo "usage: notices.sh write|check" >&2; exit 2 ;;
esac

# The platforms of .goreleaser.yaml.
platforms='linux/amd64 linux/arm64 darwin/amd64 darwin/arm64'
allowed=Apache-2.0,BSD-3-Clause,MIT,PostgreSQL
# This library offers BSD-3-Clause or GPL-2.0, and beehest takes BSD-3-Clause. go-licenses reads it as both, so the check below replaces it.
dual=kernel.org/pub/linux/libs/security/libcap/psx
dual_line='SPDX-License-Identifier: BSD-3-Clause OR GPL-2.0-only'
file=THIRD_PARTY_NOTICES
here=$(cd "$(dirname "$0")" && pwd)
# The headers of the standard library differ between Go releases, so every host reads those of the toolchain that go.mod names.
toolchain=$(sed -n 's/^toolchain //p' go.mod)
[ -z "$toolchain" ] || export GOTOOLCHAIN="$toolchain"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
goroot=$(go env GOROOT)
# Homebrew keeps the licence of Go one folder above GOROOT.
golicense=$goroot/LICENSE
[ -f "$golicense" ] || golicense=$goroot/../LICENSE

fail() {
	echo "notices: $1" >&2
	exit 1
}

# The licence texts are kept files, so each one has a checksum.
(
	cd "$here/licences" || exit 1
	for text in *.txt; do
		grep -q "^[0-9a-f]*  $text\$" SHA256SUMS || fail "scripts/licences/$text has no line in SHA256SUMS: add its checksum"
	done
	if command -v sha256sum >/dev/null 2>&1; then sha256sum -c SHA256SUMS; else shasum -a 256 -c SHA256SUMS; fi > "$work/sums" 2>&1 ||
		{ cat "$work/sums" >&2; fail "scripts/licences does not match SHA256SUMS: restore the text from the SPDX licence list"; }
)

# "label|path" for each file that the compiler reads. The label is the import path, the same on every host.
sources='{{$dir := .Dir}}{{$in := .ImportPath}}{{if .Standard}}{{$in = printf "go/src/%s" .ImportPath}}{{end}}
{{- range .GoFiles}}{{$in}}/{{.}}|{{$dir}}/{{.}}{{"\n"}}{{end}}
{{- range .SFiles}}{{$in}}/{{.}}|{{$dir}}/{{.}}{{"\n"}}{{end}}
{{- range .HFiles}}{{$in}}/{{.}}|{{$dir}}/{{.}}{{"\n"}}{{end}}'

for platform in $platforms; do
	GOOS=${platform%/*} GOARCH=${platform#*/} go list -deps -f "$sources" ./cmd/beehest >> "$work/sources"
	GOOS=${platform%/*} GOARCH=${platform#*/} go list -deps \
		-f '{{if not .Standard}}{{.Module.Path}}|{{.Module.Version}}|{{.Module.Dir}}|{{.Dir}}{{end}}' ./cmd/beehest >> "$work/packages"
	# go-licenses tells the standard library apart by GOROOT, and the one built into the binary can be that of another toolchain.
	PATH="$goroot/bin:$PATH" GOROOT="$goroot" GOOS=${platform%/*} GOARCH=${platform#*/} go-licenses check --ignore "$dual" --allowed_licenses "$allowed" ./cmd/beehest \
		> "$work/check" 2>&1 || { cat "$work/check" >&2; fail "$platform: a linked library has no licence or one that is not in $allowed"; }
done

# One line for each file: module, version, path in the module, path on disk.
sort -u "$work/packages" | while IFS='|' read -r module version moduledir dir; do
	[ -n "$module" ] || continue
	while :; do
		find "$dir" -maxdepth 1 -type f \( -iname 'LICEN[CS]E*' -o -iname 'COPYING*' -o -iname 'COPYRIGHT*' -o -iname 'NOTICE*' -o -iname 'PATENTS*' \) ! -name '*.go' |
			while read -r path; do
				printf '%s|%s|%s|%s\n' "$module" "$version" "${path#"$moduledir"/}" "$path"
			done
		[ "$dir" != "$moduledir" ] || break
		dir=${dir%/*}
	done
done | sort -u > "$work/files"

# A library with no licence file has no notice to ship.
sort -u "$work/packages" | while IFS='|' read -r module version moduledir dir; do
	[ -n "$version" ] || continue
	grep -F "$module|$version|" "$work/files" | cut -d'|' -f3 | grep -Eiq '(^|/)(licen[cs]e|copying)[^/]*$' || fail "$module $version has no licence file"
	if [ "$module" = "$dual" ]; then
		grep -Fq "$dual_line" "$moduledir/License" || fail "$dual no longer says: $dual_line"
	fi
done

# The licence file of the dual library names no holder, and BSD-3-Clause asks for the copyright notices with a binary.
: > "$work/holders"
if grep -q "^$dual|" "$work/packages"; then
	grep "^$dual/" "$work/sources" | cut -d'|' -f2 | sort -u | while read -r path; do
		grep -iE '^[[:space:]/*]*copyright (\(c\)|©|[0-9])' "$path" || true
	done | sed 's|^[[:space:]/*]*||' | sort -u > "$work/holders"
	[ -s "$work/holders" ] || fail "no compiled file of $dual has a copyright line"
fi

sort -u "$work/sources" | sed '/^$/d' | awk -v dir="$here/licences" -f "$here/notices-headers.awk" > "$work/headers"

section() {
	[ -f "$2" ] || fail "no file $2"
	printf '\n================================================================================\n%s\n================================================================================\n\n' "$1"
	cat "$2"
}

{
	echo "beehest is under the MIT licence (the file LICENSE). The program also holds the code of the Go distribution and of the libraries below."
	echo "Each section is one licence or notice file of them, or text from the headers of compiled files."
	echo "The last sections are licence texts, each with the header lines that call for it and the compiled files with these lines."
	echo "Where a library offers BSD-3-Clause or GPL-2.0, beehest takes BSD-3-Clause."
	section "Go standard library and runtime: LICENSE" "$golicense"
	section "Go standard library and runtime: PATENTS" "$goroot/PATENTS"
	while IFS='|' read -r module version name path; do
		# The licence of beehest itself ships as its own file.
		[ -n "$version" ] || [ "$name" != LICENSE ] || continue
		section "$module${version:+ $version}: $name" "$path"
	done < "$work/files"
	[ ! -s "$work/holders" ] || section "$dual: copyright lines of its compiled files" "$work/holders"
	cat "$work/headers"
} > "$work/$file"

if [ "$mode" = write ]; then
	cp "$work/$file" "$file"
elif ! cmp -s "$work/$file" "$file"; then
	diff "$file" "$work/$file" | head -n 20 >&2 || true
	fail "$file is not current: run make notices and commit it"
fi
