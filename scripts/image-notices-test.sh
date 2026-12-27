#!/bin/sh
# Check image-notices.sh against a small package database.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
status=0
dir=$(mktemp -d)
cp -R "$here/licences" "$dir/licences"

cat > "$dir/db" <<'EOF'
C:Q1aaaa=
P:zed
V:1.0-r0
L:MIT AND (BSD-2-Clause OR Zlib)
o:zed-src
c:1111111111111111111111111111111111111111
D:so:libc.musl-x86_64.so.1

P:apple
V:2.5-r1
L:MIT
o:apple
c:2222222222222222222222222222222222222222
EOF

# expect <name> <want rc> <database> <text the output must hold, or nothing>
expect() {
	rc=0
	sh "$here/image-notices.sh" "$3" "$dir/licences" "$dir/out/notices" > "$dir/log" 2>&1 || rc=$?
	if [ "$rc" -ne "$2" ] || { [ -n "$4" ] && ! grep -Fq -- "$4" "$dir/log"; }; then
		echo "FAIL $1: rc=$rc, want $2, output must hold '$4'"
		cat "$dir/log"
		status=1
	else
		echo "ok   $1"
	fi
}
# holds <text>: the file that was written holds the text.
holds() {
	grep -Fq -- "$1" "$dir/out/notices" || { echo "FAIL the file does not hold '$1'"; status=1; }
}

expect written 0 "$dir/db" ''
holds 'apple 2.5-r1 | MIT | apple | https://git.alpinelinux.org/aports/tree/?id=2222222222222222222222222222222222222222'
holds 'zed 1.0-r0 | MIT AND (BSD-2-Clause OR Zlib) | zed-src | https://git.alpinelinux.org/aports/tree/?id=1111111111111111111111111111111111111111'
[ "$(grep -n -m1 '^apple ' "$dir/out/notices" | cut -d: -f1)" -lt "$(grep -n -m1 '^zed ' "$dir/out/notices" | cut -d: -f1)" ] ||
	{ echo "FAIL the rows are not in the order of the names"; status=1; }
[ "$(grep '^Licence text: ' "$dir/out/notices" | tr '\n' ' ')" = 'Licence text: BSD-2-Clause Licence text: MIT Licence text: Zlib ' ] ||
	{ echo "FAIL the file does not hold each named text once, in order"; status=1; }
holds "$(sed -n 1p "$dir/licences/Zlib.txt")"
# A text of the list can name a holder, so the file says that the texts are not the notices of the packages.
holds 'They are not the copyright notices of the packages.'

# WITH is an operator of the expression, not a licence.
sed 's/^L:MIT$/L:MIT WITH Zlib/' "$dir/db" > "$dir/with-operator"
expect with-operator 0 "$dir/with-operator" ''

sed 's/^L:MIT$/L:Sleepycat/' "$dir/db" > "$dir/unknown-licence"
expect unknown-licence 1 "$dir/unknown-licence" 'the package apple names the licence Sleepycat, and scripts/licences has no Sleepycat.txt: add the text'
for field in 'V:2.5-r1|version' 'L:MIT|licence' 'o:apple|source package' 'c:2222222222222222222222222222222222222222|recipe commit'; do
	grep -Fxv -- "${field%|*}" "$dir/db" > "$dir/missing"
	expect "missing-${field#*|}" 1 "$dir/missing" "the package apple has no ${field#*|} in the database: see what the base image installs"
done
grep -v '^P:apple$' "$dir/db" > "$dir/missing"
expect missing-name 1 "$dir/missing" 'has no name in the database'
: > "$dir/empty"
expect no-database 1 "$dir/empty" 'no package database'
printf 'C:Q1aaaa=\n' > "$dir/nothing"
expect no-package 1 "$dir/nothing" 'lists no package'

echo changed >> "$dir/licences/MIT.txt"
expect changed-text 1 "$dir/db" 'does not match SHA256SUMS'
cp "$here/licences/MIT.txt" "$dir/licences/MIT.txt"
printf 'x\n' > "$dir/licences/extra.txt"
expect text-without-checksum 1 "$dir/db" 'extra.txt has no line in SHA256SUMS'

exit $status
