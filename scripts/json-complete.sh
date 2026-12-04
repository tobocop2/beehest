#!/bin/sh
# usage: json-complete.sh <file>...
# Reads the go test -json files that its arguments name (gotestsum --jsonfile writes them). A suite ran to the end when each package that has test files has its final line:
# the output event that names no test and whose text is exactly PASS or FAIL. The testing package prints that line when the tests of the package end. A panic, os.Exit,
# a kill of the test binary, a test timeout and a kill of go test never print it, and a failing test does not stop it. A package with only a skip event has no test files and is ignored.
# Exit 0 and no output when the suite ran to the end. Else exit 1 and one line that says why: no json file, no package in the json, no package that ran to its end,
# or the packages without the final line.

[ "$#" -gt 0 ] || { echo "error usage: json-complete.sh <file>..."; exit 2; }

for f in "$@"; do
	[ -f "$f" ] || { echo "no json file $f"; exit 1; }
done

awk '
function package(s,   a, b) {
	a = index(s, "\"Package\":\"")
	if (!a) return ""
	s = substr(s, a + 11)
	b = index(s, "\"")
	return substr(s, 1, b - 1)
}
{
	p = package($0)
	if (p == "") next
	if (!(p in seen)) { seen[p] = 1; n++; order[n] = p }
	if (index($0, "\"Test\":")) next
	if (index($0, "\"Action\":\"skip\"")) skipped[p] = 1
	if (index($0, "\"Output\":\"PASS\\n\"") || index($0, "\"Output\":\"FAIL\\n\"")) done[p] = 1
}
END {
	if (n == 0) { print "no package in the json"; exit 1 }
	for (i = 1; i <= n; i++) {
		p = order[i]
		if (p in done) { ended++; continue }
		if (!(p in skipped)) missing = missing " " p
	}
	if (ended == 0) { print "no package ran to its end"; exit 1 }
	if (missing != "") { print "no PASS or FAIL line for" missing; exit 1 }
}' "$@"
