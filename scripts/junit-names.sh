#!/bin/sh
# usage: junit-names.sh <folder or file>...
# Reads every .xml file below the arguments and prints one line for each test case: the class, the name and the state, split by tabs.
# The state is pass, fail or skipped. A failure or error child makes the state fail. A test case is keyed by class and name, so a subtest is its own test.
# The lines are sorted and each (class, name) pair is there once: a pair that the files hold with two states takes the worst (fail, then skipped).
# A class or name that holds a tab or a newline cannot be listed: the script prints one line that starts with "error " and exits with 3.
# No .xml file, or an argument that does not exist: one line that starts with "error " and exit code 2.
# The reader is awk only: each record is one tag, which the record separator "<" makes, and a skipped or failure tag belongs to the test case that is open.

prog='BEGIN { RS = "<" }
function attr(s, k) {
	if (match(s, "[ \t\n]" k "=\"[^\"]*\"")) {
		return substr(s, RSTART + length(k) + 3, RLENGTH - length(k) - 4)
	}
	return ""
}
function emit() {
	if (index(cn nm, "\t") || index(cn nm, "\n")) bad = 1; else print cn "\t" nm "\t" st
	open = 0
}
/^testcase[ \t\n]/ {
	if (open) emit()
	cn = attr($0, "classname"); nm = attr($0, "name"); st = "pass"; open = 1
	if ($0 ~ /\/>[ \t\r\n]*$/) emit()
	next
}
/^skipped[ \t\n\/>]/ { if (open) st = "skipped"; next }
/^(failure|error)[ \t\n\/>]/ { if (open) st = "fail"; next }
/^\/testcase/ { if (open) emit() }
END { if (bad) exit 3 }'

[ "$#" -gt 0 ] || { echo "error usage: junit-names.sh <folder or file>..."; exit 2; }

for arg in "$@"; do
	[ -e "$arg" ] || { echo "error $arg does not exist"; exit 2; }
done

list=$(find "$@" -type f -name '*.xml' | LC_ALL=C sort)
[ -n "$list" ] || { echo "error no .xml file below $*"; exit 2; }

work=$(mktemp -d "${TMPDIR:-/tmp}/junit-names.XXXXXX") || exit 2
trap 'rm -rf "$work"' EXIT
trap 'exit 143' HUP INT TERM

# Split the list at newlines only, so a path with a space stays one argument.
IFS='
'
set -f
# shellcheck disable=SC2086
set -- $list

awk "$prog" "$@" > "$work/lines"
code=$?

if [ "$code" -eq 3 ]; then
	echo "error a class or a test name holds a tab or a newline, so the test cases cannot be listed"
	exit 3
fi

[ "$code" -eq 0 ] || { echo "error awk exited with $code"; exit 2; }

# One line for each (class, name) pair: a test case that the reports hold with more than one state is fail when any state is fail, else skipped when any is skipped.
LC_ALL=C sort -u "$work/lines" | LC_ALL=C awk -F '\t' '
{
	key = $1 "\t" $2
	rank = ($3 == "fail") ? 3 : ($3 == "skipped") ? 2 : 1
	if (!(key in best)) order[++n] = key
	if (rank > best[key]) { best[key] = rank; state[key] = $3 }
}
END { for (i = 1; i <= n; i++) print order[i] "\t" state[order[i]] }'
