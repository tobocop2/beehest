#!/bin/sh
# usage: json-complete.sh [--build-failed] <list>
# <list> is a file in which the command of a suite lists the go test -json file of each run that it started, one path on each line (gotestsum --jsonfile writes the files).
# Each listed file is judged alone. A file shows a run to its end when each package that has test files has its final line: the output event that names no test and
# whose text is exactly PASS or FAIL. The testing package prints that line when the tests of the package end. A panic, os.Exit, a kill of the test binary, a test timeout
# and a kill of go test never print it, and a failing test does not stop it. A package with only a skip event has no test files and is ignored.
# The last line of the list needs no newline. A listed file that does not exist is a crash: the run never wrote it. An empty or missing list is a crash too.
# --build-failed counts a package whose build failed (a fail event that carries FailedBuild) as run to its end. Without it that package is a crash. The revert run of
# gate-new-tests.sh uses it, because a test of new code does not build on the merge base.
# Exit 0 and no output when every listed run ran to its end. Else exit 1 and one line that names each bad file and why.
#
# Limit: a TestMain that prints a line that is exactly PASS or FAIL itself and then exits is read as finished, because its line looks like the line of the testing package.
# The terminal event of such a package differs from the line (fail with a PASS line). The script does not compare them: a race detector exit (status 66 after a PASS line)
# and real suites are not measured.

build_failed=0
if [ "$1" = "--build-failed" ]; then
	build_failed=1
	shift
fi

[ "$#" -eq 1 ] || { echo "error usage: json-complete.sh [--build-failed] <list>"; exit 2; }
[ -s "$1" ] || { echo "no list of runs in $1"; exit 1; }

# judge <file>: prints why the run of the file did not run to its end, and fails; it prints nothing when it did.
judge() {
	[ -f "$1" ] || { echo "no json file"; return 1; }

	awk -v buildfailed="$build_failed" '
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
	if (buildfailed == 1 && index($0, "\"FailedBuild\":")) done[p] = 1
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
}' "$1"
}

bad=
runs=0
while IFS= read -r file || [ -n "$file" ]; do
	[ -n "$file" ] || continue
	runs=$((runs + 1))
	why=$(judge "$file") || bad="$bad; $file: $why"
done < "$1"

[ "$runs" -gt 0 ] || { echo "no run in the list $1"; exit 1; }
[ -z "$bad" ] || { echo "${bad#; }"; exit 1; }
