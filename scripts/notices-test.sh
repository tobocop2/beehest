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

cat > "$dir/bin/go" <<'EOF'
#!/bin/sh
if [ "$1" = env ]; then echo "$FAKE/goroot"; else cat "$FAKE/packages"; fi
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
for text in 'go licence' 'go patents' 'forked licence' 'lib licence' 'lib notice' 'example.com/lib v1.0.0: sub/NOTICE'; do
	grep -Fq "$text" "$dir/main/THIRD_PARTY_NOTICES" || { echo "FAIL the file does not hold '$text'"; status=1; }
done
if grep -Fq 'own licence' "$dir/main/THIRD_PARTY_NOTICES"; then
	echo "FAIL the file holds the licence of the main module"
	status=1
fi
expect current 0 check ''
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
printf 'GPL-2.0-only\n' > "$dir/psx/License"
expect dual-changed 1 write 'no longer says'

exit $status
