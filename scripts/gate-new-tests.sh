#!/bin/sh
# usage: gate-new-tests.sh
# A step of the gate for a candidate head. It runs in the clone of the head, after the step that ran the suite and wrote its JUnit report.
# It runs the suite on the merge base of the head and the base commit, once for each merge base, suite command and report glob (the parsed report is cached under them; a suite that fails there still gives its report, and a suite that did not run to its end or a report that cannot be used is an error),
# lists the tests that the head report holds and the base report lacks, and runs those tests on the merge base with the test files of the head copied onto it.
# A suite ran to its end when the judge of the project says so: json-complete.sh finds, in each go test -json file that NEW_TESTS_RUNS lists, the final PASS or FAIL line of each package,
# or the command in NEW_TESTS_COMPLETE exits 0 in the folder of the run (for a runner that has no go test -json file). The step does not read the exit code of the suite.
# The revert run takes a package whose build failed as ended: a test of new code does not build on the merge base, and that is red. The base suite keeps the strict judge.
# A merge base that wrote no list of its runs is older than this check: the step gives an error that says to rebase the branch onto the base commit, and keeps nothing. It has no fallback,
# because every fallback (the exit code, the JUnit report, a glob of the json files) reads a crashed run as finished.
# Limit: a TestMain that prints a line that is exactly PASS or FAIL itself and then exits is read as finished (see json-complete.sh).
#
# Environment:
#   BEEHEST_BASE_SHA   the base commit. Empty for a sync head or a landing gate: the step then runs no suite and exits 0.
#   NEW_TESTS_COMMAND  the command that runs the suite and writes the JUnit report. With NEW_TESTS_RUNS it also writes a go test -json file for each run (gotestsum --jsonfile) and lists those files in NEW_TESTS_RUNS before its first run starts.
#   NEW_TESTS_REPORT   the glob of the JUnit report files, relative to the clone.
#   NEW_TESTS_RUNS     for a Go suite: the file, relative to the clone, in which the command lists the go test -json file of each run that it starts, one path on each line.
#   NEW_TESTS_COMPLETE for any other runner: a command that the step runs in the folder of a run and that exits 0 when the run reached its end (for pytest: test -s reports/junit.xml, because pytest writes the report at the end of the session).
#                      Set exactly one of NEW_TESTS_RUNS and NEW_TESTS_COMPLETE.
#   NEW_TESTS_PATHS    the globs of the test files that the revert run copies from the head onto the merge base, split by spaces.
#   NEW_TESTS_EXEMPT   optional. The globs, in the dialect of NEW_TESTS_PATHS, of the paths that need no test (documentation, a changelog). When the head changes only such paths, the step runs no suite and exits 0.
#   NEW_TESTS_CACHE    the folder that keeps one parsed base report for each merge base. It lies outside the clone.
#
# Output, last: "new <class> <name>" for each new test, "failed <state> <class> <name>" for each new test that failed or was skipped on the head,
# "base-pass <class> <name>" for each new test that passed or was skipped on the merge base, "not-run <class> <name>" for each new test that has no case in the report of the revert run
# (its build or its import failed on the merge base, which is red but proves less than a failed assertion), each kind at most 50 lines, and then
# "end new=<n> failed=<n> base_pass=<n> not_run=<n>". Or one line "error <reason>", or one line "skip <reason>".
# Exit code: 0 when the head has a new test, none failed on the head and none passed on the merge base. Else 1.

cap=50

if [ -z "$BEEHEST_BASE_SHA" ]; then
	echo "skip the gate has no base commit, so there is no new-tests check"
	exit 0
fi

fail() {
	echo "error $*"
	exit 1
}

[ -n "$NEW_TESTS_COMMAND" ] || fail "NEW_TESTS_COMMAND is not set"
[ -n "$NEW_TESTS_REPORT" ] || fail "NEW_TESTS_REPORT is not set"
[ -n "$NEW_TESTS_PATHS" ] || fail "NEW_TESTS_PATHS is not set, so the new tests cannot be copied onto the merge base"
[ -n "$NEW_TESTS_CACHE" ] || fail "NEW_TESTS_CACHE is not set"
[ -n "$NEW_TESTS_RUNS$NEW_TESTS_COMPLETE" ] || fail "NEW_TESTS_RUNS (a Go suite) or NEW_TESTS_COMPLETE (any other runner) is not set: set exactly one"
[ -z "$NEW_TESTS_RUNS" ] || [ -z "$NEW_TESTS_COMPLETE" ] || fail "NEW_TESTS_RUNS and NEW_TESTS_COMPLETE are both set: set exactly one"

reader=$(cd "$(dirname "$0")" && pwd)/junit-names.sh
checker=$(cd "$(dirname "$0")" && pwd)/json-complete.sh
clone=$(pwd)

mb=$(git merge-base HEAD "$BEEHEST_BASE_SHA" 2> /dev/null)
[ -n "$mb" ] || fail "the head has no merge base with the commit $BEEHEST_BASE_SHA of the base branch"

work=$(mktemp -d "${TMPDIR:-/tmp}/gate-new-tests.XXXXXX") || fail "cannot make a work folder"
cleanup() {
	git -C "$clone" worktree remove --force "$work/base" > /dev/null 2>&1
	git -C "$clone" worktree remove --force "$work/revert" > /dev/null 2>&1
	rm -rf "$work"
	[ -z "$tmp" ] || rm -f "$tmp"
}
tmp=
trap cleanup EXIT
trap 'exit 143' HUP INT TERM

# names <folder>: the parsed report of the folder, as junit-names.sh prints it. The folder holds the report files that NEW_TESTS_REPORT matches.
names() {
	# shellcheck disable=SC2086
	( cd "$1" && "$reader" $NEW_TESTS_REPORT )
}

# ended <folder> [option]: prints why the suite did not run to its end in the folder, and fails; it prints nothing when the suite did. The folder holds the list that NEW_TESTS_RUNS names.
# The option (--build-failed) goes to json-complete.sh. The command of NEW_TESTS_COMPLETE takes none.
ended() {
	if [ -n "$NEW_TESTS_RUNS" ]; then
		# shellcheck disable=SC2086
		( cd "$1" && "$checker" $2 "$NEW_TESTS_RUNS" )
		return
	fi

	(
		cd "$1" || exit 1
		sh -c "$NEW_TESTS_COMPLETE" > /dev/null 2>&1 < /dev/null
		code=$?
		[ "$code" -eq 0 ] || { echo "the command in NEW_TESTS_COMPLETE exited with $code"; exit 1; }
	)
}

# listed <folder>: fails when the suite in the folder wrote no list of its runs. Only a merge base from before this check does that. A suite judged by NEW_TESTS_COMPLETE writes no list.
listed() {
	[ -z "$NEW_TESTS_RUNS" ] || [ -e "$1/$NEW_TESTS_RUNS" ] || fail "the suite of the merge base $mb wrote no list of its runs in $NEW_TESTS_RUNS. The merge base is older than the check. Rebase the branch onto $BEEHEST_BASE_SHA"
}

# The exempt skip: a head that changes at least one path, and only paths that match NEW_TESTS_EXEMPT, has no test to write. The step runs no suite.
if [ -n "$NEW_TESTS_EXEMPT" ]; then
	set -f
	specs=
	for glob in $NEW_TESTS_EXEMPT; do
		specs="$specs :(exclude,glob)$glob"
	done
	changed=$(git -C "$clone" diff --name-only --no-renames "$mb" HEAD) || fail "the paths that the head changes cannot be listed"
	# shellcheck disable=SC2086
	other=$(git -C "$clone" diff --name-only --no-renames "$mb" HEAD -- . $specs) || fail "the paths that the head changes cannot be listed"
	set +f
	if [ -n "$changed" ] && [ -z "$other" ]; then
		echo "skip the head changes only exempt paths, so it needs no new test"
		exit 0
	fi
fi

head_names="$work/head.names"
names "$clone" > "$head_names" || fail "the head report: $(cat "$head_names")"

# digest: the SHA-256 of the standard input.
digest() {
	if command -v sha256sum > /dev/null 2>&1; then sha256sum; else shasum -a 256; fi
}

# The base report: the cache holds it under the merge base and a digest of every other input of the base result (the suite command, the report glob
# and the two scripts that read the result), else the suite runs on the merge base once. A suite that fails on the merge base still gives its report. A suite that
# did not run to its end (a panic, a kill, a timeout, a package that does not build) and a report that cannot be used leave nothing in the cache.
sum=$({ printf '%s\n%s\n%s\n%s\n' "$NEW_TESTS_COMMAND" "$NEW_TESTS_REPORT" "$NEW_TESTS_RUNS" "$NEW_TESTS_COMPLETE"; cat "$reader" "$checker"; } | digest) || fail "cannot make the cache key"
base_names="$NEW_TESTS_CACHE/$mb.${sum%% *}"
if [ ! -s "$base_names" ]; then
	mkdir -p "$NEW_TESTS_CACHE" || fail "cannot make the cache folder $NEW_TESTS_CACHE"
	git -C "$clone" worktree add --detach "$work/base" "$mb" > /dev/null 2>&1 || fail "the merge base $mb cannot be checked out"
	( cd "$work/base" && sh -c "$NEW_TESTS_COMMAND" )
	listed "$work/base"
	why=$(ended "$work/base") || fail "the base suite of $mb did not run to its end ($why), so its report is not kept"
	tmp="$NEW_TESTS_CACHE/.tmp.$mb.$$"
	names "$work/base" > "$tmp" || fail "the base report: $(cat "$tmp")"
	[ -s "$tmp" ] || fail "the base report of $mb holds no test case"
	mv "$tmp" "$base_names"
fi

: > "$work/new.tsv"
: > "$work/out.new"
: > "$work/out.failed"
: > "$work/out.basepass"

# The compare: each test of the head report that the base report lacks is new. A new test that did not pass on the head is a failure.
counts=$(LC_ALL=C awk -F '\t' -v cap="$cap" -v basefile="$base_names" -v newfile="$work/new.tsv" -v newout="$work/out.new" -v failout="$work/out.failed" '
BEGIN {
	while ((getline line < basefile) > 0) { split(line, a, "\t"); seen[a[1] "\t" a[2]] = 1 }
}
{
	if (($1 "\t" $2) in seen) next
	n++
	print $1 "\t" $2 >> newfile
	if (n <= cap) print "new " $1 " " $2 >> newout
	if ($3 != "pass") { f++; if (f <= cap) print "failed " $3 " " $1 " " $2 >> failout }
}
END { print n + 0, f + 0 }' "$head_names")
new=${counts% *}
failed=${counts#* }
basepass=0
notrun=0
: > "$work/out.notrun"

# The revert run: the merge base, with the test files that the head added or changed copied onto it. A new test that does not fail there proves nothing.
if [ "$new" -gt 0 ]; then
	set -f
	specs=
	for glob in $NEW_TESTS_PATHS; do
		specs="$specs :(glob)$glob"
	done
	set +f
	# shellcheck disable=SC2086
	git -C "$clone" diff --name-only -z --no-renames --diff-filter=AM "$mb" HEAD -- $specs > "$work/paths" || fail "the test files of the head cannot be listed"
	git -C "$clone" worktree add --detach "$work/revert" "$mb" > /dev/null 2>&1 || fail "the merge base $mb cannot be checked out for the revert run"
	if [ -s "$work/paths" ]; then
		git -C "$work/revert" --literal-pathspecs checkout "$(git -C "$clone" rev-parse HEAD)" --pathspec-from-file="$work/paths" --pathspec-file-nul || fail "the test files of the head cannot be copied onto the merge base"
	fi
	( cd "$work/revert" && sh -c "$NEW_TESTS_COMMAND" )
	why=$(ended "$work/revert" --build-failed) || fail "the revert run on $mb did not run to its end ($why), so a test that it cut off is not a pass on the merge base"
	revert_names="$work/revert.names"
	names "$work/revert" > "$revert_names" || fail "the revert report: $(cat "$revert_names")"
	# A new test with a case of any state other than fail passed or was skipped there. A new test with no case at all did not build or did not import: it is red, and is named not-run.
	counts=$(LC_ALL=C awk -F '\t' -v cap="$cap" -v newfile="$work/new.tsv" -v out="$work/out.basepass" -v notout="$work/out.notrun" '
BEGIN {
	while ((getline line < newfile) > 0) { n++; order[n] = line }
}
{ seen[$1 "\t" $2] = 1 }
$3 != "fail" { ran[$1 "\t" $2] = 1 }
END {
	for (i = 1; i <= n; i++) {
		split(order[i], f, "\t")
		if (order[i] in ran) { p++; if (p <= cap) print "base-pass " f[1] " " f[2] >> out }
		else if (!(order[i] in seen)) { r++; if (r <= cap) print "not-run " f[1] " " f[2] >> notout }
	}
	print p + 0, r + 0
}' "$revert_names")
	basepass=${counts% *}
	notrun=${counts#* }
fi

cat "$work/out.new" "$work/out.failed" "$work/out.basepass" "$work/out.notrun"
echo "end new=$new failed=$failed base_pass=$basepass not_run=$notrun"

[ "$new" -ge 1 ] && [ "$failed" -eq 0 ] && [ "$basepass" -eq 0 ]
