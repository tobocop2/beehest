#!/bin/sh
# Check notices.sh against fake go and go-licenses programs.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
status=0
dir=$(mktemp -d)
dir=$(cd "$dir" && pwd -P)

dual=kernel.org/pub/linux/libs/security/libcap/psx

mkdir -p "$dir/bin" "$dir/goroot" "$dir/main/cmd/beehest" "$dir/main/internal/fork" "$dir/lib/sub/deep" "$dir/psx"
printf 'go licence\n' > "$dir/goroot/LICENSE"
printf 'go patents\n' > "$dir/goroot/PATENTS"
printf 'own licence\n' > "$dir/main/LICENSE"
printf 'forked licence\n' > "$dir/main/internal/fork/LICENSE.fork"
printf 'lib licence\n' > "$dir/lib/LICENSE"
printf 'lib notice\n' > "$dir/lib/sub/NOTICE"
printf 'SPDX-License-Identifier: BSD-3-Clause OR GPL-2.0-only\n' > "$dir/psx/License"
# Some cases change the licence texts, so the checks run a copy of the scripts.
mkdir "$dir/scripts"
cp -R "$here/notices.sh" "$here/notices-headers.awk" "$here/licences" "$dir/scripts/"
# The table also gets the licence lines of the headers below.
printf -- '-\t%s\n' 'Redistributions in binary' 'Permission is hereby granted.' 'Permission to use, copy, modify: D.' >> "$dir/scripts/licences/lines.tsv"

printf 'module example.com/main\n\ntoolchain go9.9.9\n' > "$dir/main/go.mod"
printf '// Copyright A.\n// Redistributions in binary\n// form must say so.\npackage lib\n' > "$dir/lib/one.go"
cp "$dir/lib/one.go" "$dir/lib/two.go"
printf '/*\n * Copyright B.\n * Permission is hereby granted.\n */\npackage lib\n' > "$dir/lib/star.go"
printf '// Copyright C. All rights reserved.\npackage lib\n' > "$dir/lib/plain.go"
printf '// Copyright (c) 2019 P. Holder\npackage psx\n' > "$dir/psx/doc.go"
{
	for name in one two star plain; do
		echo "example.com/lib/$name.go|$dir/lib/$name.go"
	done
	echo "$dual/doc.go|$dir/psx/doc.go"
} > "$dir/sources"

cat > "$dir/bin/go" <<'EOF'
#!/bin/sh
echo "${GOTOOLCHAIN:-}" > "$FAKE/toolchain"
case "$*" in
env*) echo "$FAKE/goroot" ;;
*GoFiles*) cat "$FAKE/sources" ;;
*) cat "$FAKE/packages" ;;
esac
EOF
cat > "$dir/bin/go-licenses" <<'EOF'
#!/bin/sh
exit "${FAKE_CHECK:-0}"
EOF
chmod 755 "$dir/bin/go" "$dir/bin/go-licenses"
export PATH="$dir/bin:$PATH" FAKE="$dir"

cat > "$dir/packages" <<EOF
example.com/main||$dir/main|$dir/main/cmd/beehest
example.com/main||$dir/main|$dir/main/internal/fork
example.com/lib|v1.0.0|$dir/lib|$dir/lib/sub/deep
$dual|v1.2.0|$dir/psx|$dir/psx
EOF

# expect <name> <want rc> <mode> <text the output must hold, or nothing>
expect() {
	rc=0
	(cd "$dir/main" && sh "$dir/scripts/notices.sh" "$3") > "$dir/out" 2>&1 || rc=$?
	if [ "$rc" -ne "$2" ] || { [ -n "$4" ] && ! grep -Fq -- "$4" "$dir/out"; }; then
		echo "FAIL $1: rc=$rc, want $2, output must hold '$4'"
		cat "$dir/out"
		status=1
	else
		echo "ok   $1"
	fi
}

expect write 0 write ''
for text in 'go licence' 'go patents' 'forked licence' 'lib licence' 'lib notice' 'example.com/lib v1.0.0: sub/NOTICE' 'Copyright (c) 2019 P. Holder'; do
	grep -Fq "$text" "$dir/main/THIRD_PARTY_NOTICES" || { echo "FAIL the file does not hold '$text'"; status=1; }
done
if grep -Fq 'own licence' "$dir/main/THIRD_PARTY_NOTICES"; then
	echo "FAIL the file holds the licence of the main module"
	status=1
fi
[ "$(cat "$dir/toolchain")" = go9.9.9 ] || { echo "FAIL go does not run with the toolchain of go.mod"; status=1; }
for text in 'Copyright A.' 'Copyright B.' '  example.com/lib/one.go' '  example.com/lib/two.go' '  example.com/lib/star.go'; do
	grep -Fq -- "$text" "$dir/main/THIRD_PARTY_NOTICES" || { echo "FAIL the file does not hold '$text'"; status=1; }
done
[ "$(grep -c 'Copyright A.' "$dir/main/THIRD_PARTY_NOTICES")" = 1 ] || { echo "FAIL a block of two files is not there once"; status=1; }
if grep -Fq 'Copyright C.' "$dir/main/THIRD_PARTY_NOTICES"; then
	echo "FAIL the file holds a header with no licence text"
	status=1
fi
expect current 0 check ''
printf '// Permission to use, copy, modify: D.\npackage lib\n' > "$dir/lib/plain.go"
expect header-appears 1 check 'is not current'
printf '// Copyright C. All rights reserved.\npackage lib\n' > "$dir/lib/plain.go"
printf 'package lib\n' > "$dir/lib/star.go"
expect header-gone 1 check 'is not current'
printf '/*\n * Copyright B.\n * Permission is hereby granted.\n */\npackage lib\n' > "$dir/lib/star.go"
mv "$dir/goroot/LICENSE" "$dir/LICENSE"
expect go-licence-above-goroot 0 check ''
export FAKE_CHECK=1
expect refused-licence 1 check 'no licence or one that is not in'
unset FAKE_CHECK
printf 'new lib licence\n' > "$dir/lib/LICENSE"
expect stale 1 check 'is not current'
mv "$dir/lib/LICENSE" "$dir/lib/README"
expect no-licence-file 1 write 'example.com/lib v1.0.0 has no licence file'
mv "$dir/lib/README" "$dir/lib/LICENSE"
printf 'package psx\n' > "$dir/psx/doc.go"
expect dual-no-holder 1 write 'has a copyright line'
printf '// Copyright (c) 2019 P. Holder\npackage psx\n' > "$dir/psx/doc.go"
printf 'GPL-2.0-only\n' > "$dir/psx/License"
expect dual-changed 1 write 'no longer says'
printf 'SPDX-License-Identifier: BSD-3-Clause OR GPL-2.0-only\n' > "$dir/psx/License"

# names <file> <comment>: a header of the library with that comment.
names() {
	printf '%s\npackage lib\n' "$2" > "$dir/lib/$1"
}
# holds <licence> <text>: the section of the licence, from its title to the next one, holds the text.
holds() {
	awk -v title="Licence text: $1" '/^Licence text: / { on = $0 == title } on' "$dir/main/THIRD_PARTY_NOTICES" | grep -Fq -- "$2" ||
		{ echo "FAIL the section of $1 does not hold '$2'"; status=1; }
}
apsl_line="Version 2.0 (the 'License'). You may not use this file except in"
lgpl_line='version 2.1 of the License, or (at your option) any later version.'
names one.go "// $apsl_line"
names two.go "// $lgpl_line"
names star.go '/* SPDX-License-Identifier: Apache-2.0 WITH LLVM-exception */'
names plain.go '// Copyright C. The GNU ld manual, the BSD systems, SMPL and MPLS.
// license that can be found in the LICENSE file.'
expect named 0 write ''
holds APSL-2.0 "  $apsl_line"
holds APSL-2.0 '  example.com/lib/one.go'
holds APSL-2.0 'APPLE PUBLIC SOURCE LICENSE'
holds LGPL-2.1-or-later "  $lgpl_line"
holds LGPL-2.1-or-later '  example.com/lib/two.go'
holds LGPL-2.1-or-later 'GNU LESSER GENERAL PUBLIC LICENSE'
holds Apache-2.0 '  SPDX-License-Identifier: Apache-2.0 WITH LLVM-exception'
holds Apache-2.0 '  example.com/lib/star.go'
holds LLVM-exception '  example.com/lib/star.go'
holds LLVM-exception 'LLVM Exceptions to the Apache 2.0 License'
[ "$(grep -c '^Licence text: ' "$dir/main/THIRD_PARTY_NOTICES")" = 4 ] || { echo "FAIL the file does not hold each called licence once"; status=1; }
if grep -Fq 'example.com/lib/plain.go' "$dir/main/THIRD_PARTY_NOTICES"; then
	echo "FAIL the file holds a file whose line calls for no text"
	status=1
fi

# unknown <name> <comment> <line that the message shows>: a licence line with no row is an error.
unknown() {
	names plain.go "$2"
	expect "$1" 1 write "example.com/lib/plain.go has a licence line that scripts/licences/lines.tsv does not hold: $3"
}
# Each comment is one line that only one part of the words matches.
while IFS='|' read -r name line; do
	unknown "$name" "// $line" "$line"
done <<'EOF'
unknown-licensed|Licensed under Apache-2.0
unknown-zlib|Under the zlib license
unknown-cc|License: CC-BY-4.0
unknown-public-domain|In the public domain.
unknown-short-name|This is LGPL-3.0 code.
unknown-identifier|Dual Apache-2.0 or BSD-3.
unknown-general-public|modify it under the terms of the GNU Affero General Public
unknown-free-software|This is free software.
unknown-later-version|or any later version.
unknown-your-option|either version 2, or (at your option) any
unknown-permission|Permission is granted to sell.
unknown-redistribution|Redistribution is allowed.
unknown-exception|With the Classpath exception.
unknown-terms|Use it on MIT terms.
unknown-under|Released under the BSD.
unknown-capitals|RELEASED UNDER THE BSD.
EOF
unknown unknown-trailing 'var x = 1 // Released under the MIT license' 'var x = 1 // Released under the MIT license'
unknown unknown-block '/*
Copyleft applies.
*/' 'Copyleft applies.'
# An identifier of the SPDX list makes a licence line, also with no other licence word.
for line in 'WTFPL' 'EUPL-1.2' 'SSPL-1.0' 'BUSL-1.1' 'OFL-1.1' 'Elastic-2.0' 'Beerware' 'Zlib.' '(NCSA)'; do
	unknown "unknown-id-$line" "// $line" "$line"
done
grep -Fq 'add a row for each' "$dir/out" || { echo "FAIL the message of an unknown line gives no next step"; status=1; }
# Each short name also counts with no version.
for line in 'EUPL' 'SSPL' 'BUSL' 'OFL'; do
	unknown "unknown-name-$line" "// Uses $line." "Uses $line."
done
names plain.go '// Copyright C. JSON, the X11 colors and W3C Trace Context.'
expect ordinary-words 0 write ''

# A comment that names a family needs a line that calls for a text of it. Lines with "-" rows cannot state a licence together.
table=$dir/scripts/licences/lines.tsv
cp "$table" "$dir/table"
printf -- '-\t%s\n' 'modify it under the terms of the GNU Lesser General Public' 'License published by the Free Software Foundation; either' >> "$table"
names plain.go '// modify it under the terms of the GNU Lesser General Public
// License published by the Free Software Foundation; either
// Software Foundation; either version 3, or (at your option) any later'
expect wrapped-lgpl 1 write 'example.com/lib/plain.go names the LGPL family in a comment, and no line of the comment calls for a text of it'
# family <name> <comment line>: a line with a "-" row that names the family.
family() {
	printf -- '-\t%s\n' "$2" >> "$table"
	names plain.go "// $2"
	expect "family-$1" 1 write "example.com/lib/plain.go names the $1 family"
}
family AGPL 'The GNU Affero General Public License.'
family GPL 'The GNU General Public License.'
family MPL 'The Mozilla Public License.'
family APSL 'The Apple Public Source License.'
family Apache 'The Apache License.'
family EPL 'The Eclipse Public License.'
family EUPL 'The European Union Public Licence.'
family SSPL 'The Server Side Public License.'
family CDDL 'The Common Development and Distribution License.'
family GCC 'The Runtime Library Exception applies.'
family LLVM 'With the LLVM exception.'
# A Lesser GPL name needs no GPL text. The call of one comment does not count for the next.
printf 'LGPL-2.1-or-later\t%s\n' 'Under the GNU Lesser General Public License, version 2.1.' >> "$table"
names plain.go '// Under the GNU Lesser General Public License, version 2.1.'
expect lesser-needs-lesser-only 0 write ''
printf -- '-\t%s\n' 'See the GNU Lesser General Public License.' >> "$table"
names plain.go '// Under the GNU Lesser General Public License, version 2.1.
var x = 1
// See the GNU Lesser General Public License.'
expect second-comment 1 write 'example.com/lib/plain.go names the LGPL family'
cp "$dir/table" "$table"

# A new year in the copyright line of the Free Software Foundation needs no new row. Another holder or other words do.
names plain.go '// Copyright (C) 1991-2031 Free Software Foundation, Inc.'
expect new-years 0 write ''
names plain.go '// Copyright (C) 2031 Free Software Foundation, Inc.'
expect one-new-year 0 write ''
unknown other-holder 'Copyright (C) 2031 Free Software Foundation Europe.' 'Copyright (C) 2031 Free Software Foundation Europe.'
unknown more-words 'Copyright (C) 2031 Free Software Foundation, Inc. GPL.' 'Copyright (C) 2031 Free Software Foundation, Inc. GPL.'
names plain.go '// Copyright C. All rights reserved.'
ids=$dir/scripts/licences/spdx-ids.txt
mv "$ids" "$dir/spdx-ids"
sed '/ spdx-ids.txt$/d' "$here/licences/SHA256SUMS" > "$dir/scripts/licences/SHA256SUMS"
expect no-identifier-list 1 write 'spdx-ids.txt: restore it'
mv "$dir/spdx-ids" "$ids"
cp "$here/licences/SHA256SUMS" "$dir/scripts/licences/SHA256SUMS"

apsl=$dir/scripts/licences/APSL-2.0.txt
sums=$dir/scripts/licences/SHA256SUMS
mv "$apsl" "$dir/apsl"
expect listed-text-gone 1 write 'does not match SHA256SUMS'
grep -v ' APSL-2.0.txt$' "$here/licences/SHA256SUMS" > "$sums"
expect missing-text 1 write 'example.com/lib/one.go has a licence line for APSL-2.0, and scripts/licences has no APSL-2.0.txt'
cp "$here/licences/SHA256SUMS" "$sums"
cp "$dir/apsl" "$apsl"
echo changed >> "$apsl"
expect changed-text 1 write 'does not match SHA256SUMS'
cp "$dir/apsl" "$apsl"
printf 'x\n' > "$dir/scripts/licences/extra.txt"
expect text-without-checksum 1 write 'extra.txt has no line in SHA256SUMS'

exit $status
