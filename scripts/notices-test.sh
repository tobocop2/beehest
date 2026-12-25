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
	(cd "$dir/main" && sh "$here/notices.sh" "$3") > "$dir/out" 2>&1 || rc=$?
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

exit $status
