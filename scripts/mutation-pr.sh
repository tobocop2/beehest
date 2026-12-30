#!/bin/sh
# Run gremlins on the lines that a change touches, and fail if no mutant was applied.
#
# Usage: scripts/mutation-pr.sh BASE
#   BASE is the branch or commit that the pull request targets, for example origin/integration/r1.
#   There is no default, because the base differs from one pull request to the next.
#   MUTATION_TIMEOUT is the time limit for the gremlins run, a positive whole number of seconds. The default is 3600 when
#   the diff changes a non-test Go file in internal/flow or below it, otherwise 1200.
#   The number of gremlins workers comes from .gremlins.yaml at the module root.
#   A run that exceeds the limit has no verdict: it prints "mutation-pr: no verdict: <reason>" as its last "mutation-pr:" line
#   and exits 1. The reason names the limit, the folder and the step that used the time. A run in internal/flow has no verdict
#   either when tests that fail with a mutant pass with it without the tests beside them. The reason then says so.
#   The script needs git, go, gremlins, jq and timeout (or gtimeout) on the path.
#   The "not applicable" result needs git only.
#
# Gremlins reports LIVED only for a test run that exited 0. A test run that gremlins could not judge (a kill by a signal, a
# run that did not start, a test binary that did not run) it reports as ERRORED. So a LIVED mutant is a weak test and prints
# a finding. An ERRORED mutant prints "mutation-pr: run error path:line TYPE: <reason>", is not counted in the end marker,
# and fails the run.
#
# Gremlins has no package filter. Its coverage run and its mutants cover the module, or the folder that it starts on. So the
# script starts gremlins once for each folder that holds a changed non-test Go file, and drops each folder below another
# changed folder. A changed file in the module root gives one start on ".". A folder that the diff deleted is dropped.
# A start on a folder runs in that folder, with the absolute path of the folder as its argument and the git setting
# diff.relative=true. Gremlins matches the lines of the diff to mutants by file path, and gives mutants paths relative to
# the folder that it starts on, so the setting makes the paths of its own diff equal to them. The script prefixes the
# names of each report with the folder, and merges the reports, so that the checks below read paths from the module root.
# A start on a folder reads the .gremlins.yaml of the module root, because gremlins finds the module root from that folder.
#
# MUTATION_TIMEOUT is one deadline for the whole run. Each start gets the time that is left, and with no time left the run
# has no verdict. The script also appends -timeout=<limit>s to GOFLAGS: the coverage run of gremlins sets no -timeout, so go
# test would stop it at 10 minutes. The test run of each mutant sets its own -timeout, which wins over GOFLAGS.
#
# The suite of internal/flow alone can take longer than the limit, and gremlins runs it once for the coverage and once for
# each mutant. So a start on that folder, or on one below it, has two parts. First gremlins runs with the tests of the test
# files that the diff changes. A mutant that a part of the suite kills is killed. A mutant that timed out runs once more, alone,
# against the same tests, with a limit of 10 minutes. If it times out again, and these tests pass on the clean code in half of that
# time, it is TIMED OUT. Then each mutant that is left runs alone against every test of its package.
# Each verdict compares two runs that differ in the mutant only. So the tests that failed in the run of every test run again
# without the others: once with the mutant, and once on the clean code. The mutant is killed when they fail with it and pass without it.
# If they pass with it, they failed because of the tests beside them, and the mutant is "not judged". If they fail on the clean
# code, the run fails.
# A mutant with no time left is "not judged", by name, and the run has no verdict.
#
# "Applied" means killed + lived + timed out, counted from the JSON report of gremlins.
# The run fails when gremlins exits with a non-zero status, when applied is 0 with a mutant on a changed line,
# or when a mutant lived. A run that ends with no verdict prints the lived mutants of the folders that it judged.
# A run with lived mutants prints two lines for each, at most 50 mutants: "finding: path:line: a mutant lived: TYPE"
# and, after the counts line, the marker line "mutation-pr: lived path:line TYPE". A summary line follows, with the
# full count and the number of finding lines printed.
# The end marker "mutation-pr: end count=N printed=P" is the last "mutation-pr:" line of every run that prints a result
# line ("not applicable", "no candidate" or the counts line). N is the number of lived mutants, and P is the number of
# marker lines. A run that stops before its result line is a tool error and prints no end marker.
# A diff with no Go source change prints "not applicable" and exits 0. A git diff that fails is an error.
# So is a list of changed folders that cannot be built, and a changed name that git quotes: a name with a quote, a
# backslash, a tab or a newline.
# A diff whose changed non-test lines hold no operator that gremlins mutates prints "no candidate: <reason>" and
# exits 0, with no counts line. The script reads that from a report whose mutants are all skipped, and only after it
# proves that the report matches the diff: each file of the report exists, and the mutants that the report does not
# skip are exactly the mutants on the changed lines of the diff that gremlins runs. An empty report,
# or one that does not match, fails.
#
# The dash of the Arch Linux packages 0.5.13.4-1 and 0.5.13.5-1 adds bytes to a value with non-ASCII bytes in x=$y and
# x=$(command), in the C locale. So a changed name or a ref reaches a variable only with "read", with a trim such as
# x=${y#z}, or as the argument export "x=$y", and the lists of names go through pipes and files. The paths of the temporary
# files are assignments: with such a dash, a TMPDIR with non-ASCII characters stops the script.
set -eu

if [ $# -ne 1 ] || [ -z "$1" ]; then
	echo "usage: scripts/mutation-pr.sh BASE   (BASE is the branch the pull request targets, for example origin/integration/r1)" >&2
	exit 2
fi
export "base=$1"
limit=${MUTATION_TIMEOUT:-}
# Only a positive whole number: 0 would remove the bound, and a word would fail inside timeout as a gremlins exit code.
# An unset or empty value takes the default, which is chosen after the diff is read.
case $limit in
*[!0-9]* | 0*)
	echo "mutation-pr: MUTATION_TIMEOUT is \"$limit\". Set it to a positive whole number of seconds, such as 1200."
	exit 2
	;;
esac

# The end marker of a run with no lived mutant. A reader of the job log takes a log with no end marker as cut.
none_lived='mutation-pr: end count=0 printed=0'

# With CDPATH set, cd looks for a relative folder in other places first.
unset CDPATH
cd "$(dirname "$0")/.."

git rev-parse --verify --quiet "$base^{commit}" >/dev/null || { echo "mutation-pr: $base is not a commit or branch"; exit 1; }
git merge-base "$base" HEAD >/dev/null 2>&1 || { echo "mutation-pr: no merge base between $base and HEAD (shallow clone?)"; exit 1; }

# An empty diff makes gremlins treat every line as changed and mutate the whole tree. Stop before that.
# The checks up to "not applicable" need git only, so a change with no Go source change needs no other tool.
differs=0
git diff --merge-base "$base" --exit-code --name-only -- '*.go' ':!*_test.go' >/dev/null || differs=$?
[ "$differs" -le 1 ] || { echo "mutation-pr: git diff against $base failed"; exit 1; }
if [ "$differs" -eq 0 ]; then
	echo "mutation-pr: not applicable: no Go source change against $base"
	echo "$none_lived"
	exit 0
fi

report=$(mktemp "${TMPDIR:-/tmp}/mutation-pr.XXXXXX")
exitdir=$(mktemp -d "${TMPDIR:-/tmp}/mutation-pr-work.XXXXXX")
# A run with no verdict keeps what it judged, for the next run of the same commit against the same base. A run with a verdict drops it.
cache=
keep=
trap 'rm -f "$report"; rm -rf "$exitdir"; [ -n "$keep" ] || [ -z "$cache" ] || rm -rf "$cache"' EXIT
# A signal says nothing about the change, so the run has no verdict. A trap that only cleans up would let the run go on. Once the
# reports of the starts can be read, the trap below also prints the mutants that lived.
trap 'echo "mutation-pr: no verdict: a signal ended the run"; exit 1' HUP INT TERM

# The names of the changed files, read once: each later step reads this file. core.quotePath=false keeps a name with
# non-ASCII characters as it is. git still quotes some names, and the folder of a quoted name is no folder of the tree.
git -c core.quotePath=false diff --merge-base "$base" --name-only -- '*.go' ':!*_test.go' >"$exitdir/gofiles" || { echo "mutation-pr: git diff against $base failed"; exit 1; }
quoted=0
grep '^"' "$exitdir/gofiles" >"$exitdir/quoted" || quoted=$?
[ "$quoted" -le 1 ] || { echo "mutation-pr: the list of changed names cannot be read"; exit 1; }
if [ "$quoted" -eq 0 ]; then
	printf '%s\n' "mutation-pr: git quotes a changed name, so its folder cannot be found: $(paste -sd ' ' "$exitdir/quoted"). Rename the file."
	exit 1
fi

# In internal/flow, a mutant that the changed tests do not kill runs against the whole suite, which takes many minutes, so
# the default limit is 3600 there. Every other run keeps 1200.
if [ -z "$limit" ]; then
	limit=1200
	if grep -q '^internal/flow/' "$exitdir/gofiles"; then
		limit=3600
	fi
fi

# The paths of the diff are relative to the top of the repository, and the folders of the starts are relative to the module
# root. The two agree only when this folder is both the top of the repository and the module root. Check both.
[ -z "$(git rev-parse --show-prefix)" ] || { echo "mutation-pr: $PWD is not the top folder of its git repository"; exit 1; }
[ -f go.mod ] || { echo "mutation-pr: $PWD has no go.mod, so it is not the module root"; exit 1; }

# The folders of the starts: the folder of each changed file, with each folder below another changed folder dropped, and
# only ".", when a changed file is in the module root. A folder that the diff deleted is dropped.
unbuilt='mutation-pr: the list of changed folders cannot be built'
awk '
	{ d = "."; if (match($0, /\/[^\/]*$/) > 0) d = substr($0, 1, RSTART - 1); set[d] = 1 }
	END {
		if ("." in set) { print "."; exit }
		for (d in set) {
			keep = 1
			for (e in set) if (e != d && index(d, e "/") == 1) keep = 0
			if (keep) print d
		}
	}' "$exitdir/gofiles" >"$exitdir/alldirs" || { echo "$unbuilt"; exit 1; }
sort "$exitdir/alldirs" >"$exitdir/dirs" || { echo "$unbuilt"; exit 1; }
while IFS= read -r folder; do
	if [ -d "$folder" ]; then printf '%s\n' "$folder"; fi
done <"$exitdir/dirs" >"$exitdir/folders"
if [ ! -s "$exitdir/folders" ]; then
	echo "mutation-pr: no candidate: the folder of each changed file is gone: $(paste -sd ' ' "$exitdir/gofiles")"
	echo "$none_lived"
	exit 0
fi

command -v gremlins >/dev/null 2>&1 || { echo "mutation-pr: gremlins is not on the path"; exit 1; }
command -v jq >/dev/null 2>&1 || { echo "mutation-pr: jq is not on the path"; exit 1; }
command -v go >/dev/null 2>&1 || { echo "mutation-pr: go is not on the path"; exit 1; }
if command -v timeout >/dev/null 2>&1; then
	limiter=timeout
elif command -v gtimeout >/dev/null 2>&1; then
	limiter=gtimeout
else
	echo "mutation-pr: neither timeout nor gtimeout is on the path"
	exit 1
fi

# "go env GOFLAGS" gives the value that go would read: the variable, or else the file that "go env -w" writes.
# The variable replaces the file in go, so the script merges the value into the variable it sets.
goflags=$(go env GOFLAGS) || { echo "mutation-pr: go env GOFLAGS failed"; exit 1; }
export GOFLAGS="${goflags:+$goflags }-timeout=${limit}s"

# gremlins runs its own "git diff" and drops the first part of each path, which it expects to be "a/" or "b/".
# With diff.noprefix that part is a folder of the path, and gremlins skips the mutants of each file in a subfolder.
# So give its git the two settings that keep "a/" and "b/", the prefixes that the diff of this script also has.
# They go after the settings that the environment already holds, and git lets the last one win.
git_config_count=${GIT_CONFIG_COUNT:-0}
export "GIT_CONFIG_KEY_$git_config_count=diff.noprefix" "GIT_CONFIG_VALUE_$git_config_count=false"
export "GIT_CONFIG_KEY_$((git_config_count + 1))=diff.mnemonicPrefix" "GIT_CONFIG_VALUE_$((git_config_count + 1))=false"
export GIT_CONFIG_COUNT=$((git_config_count + 2))

# Two lines for each lived mutant of the merged report, at most 50 mutants.
print_lived() {
	jq -r '[.files[]? | .file_name as $file | .mutations[]? | select(.status == "LIVED") | "\($file):\(.line) \(.type)"] | .[:50] | (.[] | "finding: " + sub(" "; ": a mutant lived: ")), (.[] | "mutation-pr: lived " + .)' "$report" || { echo "mutation-pr: the gremlins report is not readable"; exit 1; }
}

merge_reports() {
	jq -s '{files: (map(.files) | add)}' "$exitdir"/prefixed.* >"$report"
}

# The lived mutants of the starts that ended, for a run that stops before its result line.
print_lived_so_far() {
	[ "$reports" -gt 0 ] || return 0
	merge_reports
	print_lived
}

# Print that the run reached no verdict, and why, and stop. The remediation workflow runs such a run again and starts no fix.
# A mutant that lived before the time ended is a finding all the same.
no_verdict() {
	keep=1
	print_lived_so_far
	printf '%s\n' "mutation-pr: no verdict: $1"
	exit 1
}

over_limit() {
	no_verdict "the run exceeded MUTATION_TIMEOUT=${limit}s $1"
}

# The tests of the test files that the diff changes in a folder or below it, one name on each line.
changed_tests() {
	git -c core.quotePath=false diff --merge-base "$base" --name-only --diff-filter=d -- "$1/*_test.go" >"$exitdir/testfiles" || return 1
	while IFS= read -r name; do
		sed -nE 's/^func ((Test|Example|Fuzz)[A-Za-z0-9_]*)\(.*/\1/p' "$name" || return 1
	done <"$exitdir/testfiles"
}

# Start gremlins on one folder, for the time that is left. A folder other than "." gets diff.relative=true, so that the
# paths of the diff of gremlins are relative to the folder, like its mutants.
# A fourth argument is a -run pattern: only those tests run. Their coverage run can be so short that the time limit that gremlins
# derives from it stops a slow test, so each mutant gets 2 minutes or more.
start_gremlins() {
	export "folder=$1"
	left=$2 out=$3 path=.
	if [ "$folder" != . ]; then
		export "path=$PWD/$folder"
		export "GIT_CONFIG_KEY_$GIT_CONFIG_COUNT=diff.relative" "GIT_CONFIG_VALUE_$GIT_CONFIG_COUNT=true"
		export GIT_CONFIG_COUNT=$((GIT_CONFIG_COUNT + 1))
	fi
	if [ -z "$4" ]; then
		cd "$folder" && "$limiter" -k 30 "$left" gremlins unleash --diff "$base" --output "$out" "$path" </dev/null
	else
		export "GOFLAGS=$GOFLAGS -run=$4"
		cd "$folder" && "$limiter" -k 30 "$left" gremlins unleash --diff "$base" --output "$out" "$path" --timeout-min 2m </dev/null
	fi
}

# Run a command for the time that is left, which it reads from "left". With no time left it does not start, and the status is that
# of timeout: 0 seconds would mean no limit.
within() {
	left=$((limit - ($(date +%s) - started)))
	[ "$left" -gt 0 ] || return 124
	"$@"
}

# Run one mutant of a folder, by its id, against the tests of a -run pattern, or against every test with an empty pattern. The
# fourth argument is the time limit of the mutant in seconds, and all of the time that is left when it is empty. gremlins makes no
# coverage run for --mutant, and its status says how the mutant ended. The tests of internal/flow wait more than they compute, and
# go test runs one for each core at once by default. On 4 cores the suite then takes about 4300 s, more than the limit. With 16 at
# once it took 1474 s. gremlins does not show the output of the tests, so a "go" that comes first on the path keeps it in a file.
judge_mutant() {
	: >"$exitdir/tests-output"
	export "GOFLAGS=$GOFLAGS${3:+ -run=$3} -parallel=16" "MUTATION_GO=$(command -v go)" "MUTATION_TESTS_OUTPUT=$exitdir/tests-output"
	export "PATH=$exitdir/bin:$PATH"
	cd "$1" && "$limiter" -k 30 "$left" gremlins unleash --mutant "$2" --timeout-min "${4:-$left}s" "$PWD" </dev/null
}

# The "go" of judge_mutant: it keeps the output of "go test" and gives it on, with the same status.
: >"$exitdir/beside"
mkdir "$exitdir/bin"
cat >"$exitdir/bin/go" <<'EOF'
#!/bin/sh
[ "$1" = test ] || exec "$MUTATION_GO" "$@"
code=0
"$MUTATION_GO" "$@" >"$MUTATION_TESTS_OUTPUT" 2>&1 || code=$?
cat "$MUTATION_TESTS_OUTPUT"
exit "$code"
EOF
chmod 755 "$exitdir/bin/go"

# The tests that failed in an output of go test, as a list with "|" between the names.
failed_tests() {
	sed -nE 's/^--- FAIL: ([^ /]+) .*/\1/p' "$1" | sort -u | paste -sd '|' -
}

# Run the tests of a -run pattern on the clean code, in the package of a mutant and with the same -parallel, and every test of the
# package with an empty pattern. A third argument is a time limit in seconds. A run of no test is no proof.
check_clean() {
	export "package=$(dirname "${1%%:*}")" "GOFLAGS=$GOFLAGS -parallel=16"
	[ "$left" -le "${3:-$left}" ] || left=$3
	code=0
	"$limiter" -k 30 "$left" go test -count=1 -run "${2:-.}" "./$package" </dev/null >"$exitdir/clean" 2>&1 || code=$?
	! grep -q 'no tests to run' "$exitdir/clean" || code=1
	return "$code"
}

# Write how a mutant ended into the report.
set_state() {
	jq --arg id "$1" --arg state "$2" '(.files[]?.mutations[]? | select(.id == $id) | .status) = $state' "$exitdir/report" >"$exitdir/judged" || return 1
	cat "$exitdir/judged" >"$exitdir/report"
}

# The state that an earlier run of this commit gave a mutant. It fails when there is none.
kept() {
	[ -n "$cache" ] && [ -r "$cache/mutants" ] && awk -F '\t' -v id="$1" '$1 == id { state = $2 } END { if (state == "") exit 1; print state }' "$cache/mutants"
}

# Keep how a mutant ended. A write that fails only loses the saving.
keep_state() {
	[ -z "$cache" ] || printf '%s\t%s\n' "$1" "$2" >>"$cache/mutants" || :
}

# Run each mutant that timed out under the changed tests once more, alone, against the same tests, with a longer limit: gremlins
# derives the first limit from a short coverage run, and mutants that run side by side slow each other down. A mutant that
# is killed or times out again keeps that status only when the same tests pass on the clean code in half of the longer limit.
# Any other end leaves the mutant for the run of every test.
judge_timed_out() {
	jq -r '.files[]?.mutations[]? | select(.status == "TIMED OUT") | .id' "$exitdir/report" >"$exitdir/again" || return 1
	while IFS= read -r id; do
		if ! state=$(kept "$1 $id"); then
			code=0
			(within judge_mutant "$1" "$id" "$2" 600) || code=$?
			case $code in
			(0) state=KILLED ;;
			(15) state='TIMED OUT' ;;
			(*) state=LEFT ;;
			esac
			[ "$state" = LEFT ] || (within check_clean "$id" "$2" 300) || state=LEFT
			[ "$state" = LEFT ] || keep_state "$1 $id" "$state"
		fi
		set_state "$id" "$state" || return 1
	done <"$exitdir/again"
}

# Judge the mutants of a report that the tests of the changed test files did not kill, one after the other, and write how each
# one ended into the report. When the output of the failed run names no test, as in a crash, the clean run has every test, so the
# two runs differ in the mutant only and no other run is needed.
# A mutant that the time limit stops, and each one after it, is "NOT JUDGED". So is each one from a red clean run on.
judge_left() {
	jq -r '.files[]?.mutations[]? | select(.status == "LIVED" or .status == "NOT COVERED" or .status == "LEFT") | .id' "$exitdir/report" >"$exitdir/left" || return 1
	echo "mutation-pr: $1: every test of the folder judges the $(grep -c . "$exitdir/left" || :) mutant(s) that the tests of the changed test files did not kill"
	while IFS= read -r id; do
		if state=$(kept "$1 $id"); then
			echo "mutation-pr: $id: $state in an earlier run of this commit"
			set_state "$id" "$state" || return 1
			continue
		fi
		code=15
		if [ ! -s "$exitdir/red" ]; then
			code=0
			(within judge_mutant "$1" "$id" "" "") || code=$?
			export "names=$(failed_tests "$exitdir/tests-output")"
			[ -z "$names" ] || export "names=^($names)\$"
			if [ "$code" -eq 0 ] && [ -n "$names" ]; then
				(within judge_mutant "$1" "$id" "$names" "") || code=$?
				if [ "$code" -eq 13 ]; then
					echo "mutation-pr: $id: tests failed with this mutant, but they pass with it when they run without the other tests: $names"
					echo "$id" >>"$exitdir/beside"
					code=15
				fi
			fi
			if [ "$code" -eq 0 ]; then
				(within check_clean "$id" "$names") || code=$?
				case $code in
				(0 | 124 | 137) ;;
				(*)
					cat "$exitdir/clean"
					echo "finding: $1: tests fail on the code without a mutant, with 16 tests at once, so they judge no mutant: $(failed_tests "$exitdir/clean")" >"$exitdir/red"
					code=15
					;;
				esac
			fi
		fi
		case $code in
		(0) state=KILLED ;;
		(13) state=LIVED ;;
		(15 | 124 | 137) state='NOT JUDGED' ;;
		(16) state='NOT VIABLE' ;;
		(17) state=ERRORED ;;
		(*)
			[ "$code" -le 128 ] || no_verdict "a signal ended gremlins in the run of the mutant $id"
			echo "mutation-pr: gremlins exited with status $code"
			exit "$code"
			;;
		esac
		case $state in (KILLED | LIVED | 'NOT VIABLE') keep_state "$1 $id" "$state" ;; esac
		set_state "$id" "$state" || return 1
	done <"$exitdir/left"
}

# One "path line" for each line that gremlins reads as changed for the start on a folder. gremlins v0.8.0 runs
# "git diff --relative --merge-base BASE" in that folder, so this runs the same diff there, and a git setting of the repository,
# such as diff.renames or diff.context, acts on both alike. In that diff, a file that moved into the folder is a new file.
# gremlins takes each added line by itself, so a line between two edits is not changed, and it takes every line of a file that
# git does not track: that file gives "path *". Each hunk header gives the number of old and new lines that follow it, so the
# loop reads those lines as the hunk and never as a header. A "\ No newline" line is not counted in a header. The fixed
# prefixes keep the "+++ b/" line when diff.noprefix or diff.mnemonicPrefix is set.
changed_lines() {
	prefix=
	[ "$1" = . ] || export "prefix=$1/"
	# core.quotePath=false keeps a name with non-ASCII characters as it is, as gremlins reads it.
	git -C "$1" -c core.quotePath=false diff --relative --merge-base "$base" --no-color --no-ext-diff --src-prefix=a/ --dst-prefix=b/ >"$exitdir/diff" || return 1
	git -C "$1" -c core.quotePath=false ls-files --others --exclude-standard >"$exitdir/untracked" || return 1
	# git ends the "+++ " line of a name that holds a space with a tab.
	tab=$(printf '\t')
	{
		file=
		oldleft=0
		newleft=0
		number=0
		while IFS= read -r line; do
			case $line in ('\'*) continue ;; esac
			if [ "$oldleft" -gt 0 ] || [ "$newleft" -gt 0 ]; then
				case $line in
				('+'*)
					[ -z "$file" ] || printf '%s %s\n' "$prefix$file" "$number"
					newleft=$((newleft - 1)) number=$((number + 1))
					;;
				('-'*) oldleft=$((oldleft - 1)) ;;
				(*) oldleft=$((oldleft - 1)) newleft=$((newleft - 1)) number=$((number + 1)) ;;
				esac
				continue
			fi
			case $line in
			('+++ b/'*) file=${line#'+++ b/'} file=${file%"$tab"} ;;
			('+++ '*) file= ;;
			('@@ '*)
				old=${line#'@@ -'}
				old=${old%% *}
				new=${line#'@@ -'*' +'}
				new=${new%% *}
				case $old in (*,*) oldleft=${old#*,} ;; (*) oldleft=1 ;; esac
				case $new in (*,*) newleft=${new#*,} number=${new%,*} ;; (*) newleft=1 number=$new ;; esac
				;;
			esac
		done
	} <"$exitdir/diff"
	while IFS= read -r name; do
		[ -z "$name" ] || printf '%s *\n' "$prefix$name"
	done <"$exitdir/untracked"
}

# One start for each folder. The deadline of the run starts at the first start. The report of a start names files relative
# to its folder, so each report gets the folder as a prefix, and the reports merge into one. A start with no report found
# no mutant in its folder.
started=
reports=0
noreport=
unwalked=
# A tree with a change that is not committed keeps nothing: the commit does not name what the run judges.
if tree=$(git status --porcelain) && [ -z "$tree" ]; then
	cache=${XDG_CACHE_HOME:-${HOME:-/nonexistent}/.cache}/beehest-mutation/$(git rev-parse HEAD)-$(git merge-base "$base" HEAD)
	mkdir -p "$cache" 2>/dev/null || cache=
fi
trap 'no_verdict "a signal ended the run"' HUP INT TERM
while IFS= read -r folder; do
	now=$(date +%s)
	[ -n "$started" ] || started=$now
	left=$((limit - (now - started)))
	[ "$left" -gt 0 ] || over_limit "before the start on $folder"
	pattern=
	case $folder in
	(internal/flow | internal/flow/*)
		changed_tests "$folder" >"$exitdir/tests" || { echo "mutation-pr: the changed tests of $folder cannot be read"; exit 1; }
		# With no changed test the pattern matches no test, and every mutant is left for the second part.
		pattern="^($(paste -sd '|' "$exitdir/tests"))\$"
		;;
	esac
	changed_lines "$folder" >>"$exitdir/changed" || { echo "mutation-pr: git diff against $base failed"; exit 1; }
	saved=
	[ -z "$cache" ] || saved=$cache/report-$(printf '%s' "$folder" | tr / %)
	if [ -n "$saved" ] && [ -s "$saved" ]; then
		echo "mutation-pr: $folder: judged in an earlier run of this commit"
		reports=$((reports + 1))
		cp "$saved" "$exitdir/prefixed.$reports"
		continue
	fi
	code=0
	# The output goes to a file and not through a pipe: a test program that outlives gremlins would hold a pipe open.
	(start_gremlins "$folder" "$left" "$exitdir/report" "$pattern") >"$exitdir/output" 2>&1 || code=$?
	cat "$exitdir/output"
	if [ "$code" -eq 124 ] || [ "$code" -eq 137 ]; then
		# gremlins ends this line when its coverage run ends.
		if grep -q '^Gathering coverage\.\.\. done' "$exitdir/output"; then
			over_limit "in the test runs of the mutants of $folder"
		fi
		over_limit "in the coverage run of $folder, before the first mutant"
	fi
	# A status above 128 is that of a signal. gremlins also shuts down on a signal by itself, says so and can end with status 0 and a
	# report of a part of the mutants.
	if [ "$code" -gt 128 ] || grep -q '^Shutting down gracefully' "$exitdir/output"; then
		no_verdict "a signal ended gremlins in the run of $folder"
	fi
	# Status 20 of gremlins v0.8.0 means that --diff changed Go files, but none of them is a file the run walked, for
	# example a file under testdata (docs/docs/usage/commands/unleash/index.md, exit codes; DiffMatchedNoFile in
	# internal/execution/execution.go). The base run called this a report with every mutant skipped: no candidate.
	if [ "$code" -eq 20 ]; then
		export "unwalked=${unwalked:+$unwalked, }$folder"
		continue
	fi
	# Status 19 means that every mutant ended TIMED OUT, ERRORED or NOT VIABLE (NoVerdict in the same file). gremlins writes
	# the report first, so the script reads it like the report of status 0, and the status logic below decides.
	if [ "$code" -ne 0 ] && [ "$code" -ne 19 ]; then
		echo "mutation-pr: gremlins exited with status $code"
		exit "$code"
	fi
	if [ -s "$exitdir/report" ]; then
		[ -z "$pattern" ] || { judge_timed_out "$folder" "$pattern" && judge_left "$folder"; } || { echo "mutation-pr: the gremlins report is not readable"; exit 1; }
		reports=$((reports + 1))
		jq --arg folder "$folder" '.files = ((.files // []) | map(.file_name |= (if $folder == "." then . else $folder + "/" + . end)))' "$exitdir/report" >"$exitdir/prefixed.$reports" || { echo "mutation-pr: the gremlins report is not readable"; exit 1; }
		: >"$exitdir/report"
		if [ -s "$exitdir/red" ]; then
			print_lived_so_far
			cat "$exitdir/red"
			exit 1
		fi
		# The report of a folder is kept when each of its mutants has a verdict.
		if [ -n "$saved" ] && jq -e 'all(.files[]?.mutations[]?; .status != "ERRORED" and .status != "NOT JUDGED")' "$exitdir/prefixed.$reports" >/dev/null; then
			cp "$exitdir/prefixed.$reports" "$saved" || :
		fi
	else
		export "noreport=${noreport:+$noreport, }$folder"
	fi
done <"$exitdir/folders"

# No start has a report and a start ended with status 20: the base report of that folder was all skipped, and a folder with
# no report found no mutant. So there is no candidate.
if [ "$reports" -eq 0 ] && [ -n "$unwalked" ]; then
	echo "mutation-pr: no candidate: gremlins walked none of the changed Go files in $unwalked"
	echo "$none_lived"
	exit 0
fi

# gremlins writes no report when it finds no mutant in the folder, on a changed line or not.
[ "$reports" -gt 0 ] || { echo "mutation-pr: gremlins wrote no report: it found no mutant in $noreport"; exit 1; }
merge_reports

# The merged report lists every mutant of the changed folders, and marks "SKIPPED" each one that is not on a changed line.
# A path mismatch also marks every mutant skipped, so the report must prove its paths: each file that it names
# must be a file under the module root. Only then does "all skipped" mean "no candidate".
jq -r '.files[]?.file_name' "$report" >"$exitdir/names" || { echo "mutation-pr: the gremlins report is not readable"; exit 1; }
while IFS= read -r name; do [ -z "$name" ] || [ -f "$name" ] || printf '%s ' "$name"; done <"$exitdir/names" >"$exitdir/unknown"
if [ -s "$exitdir/unknown" ]; then
	echo "mutation-pr: the gremlins report names files that are not under $PWD: $(sed 's/ $//' "$exitdir/unknown"). Its paths do not match the diff."
	exit 1
fi

# gremlins skips each mutant that is not on a changed line of its own diff. A skipped mutant on a changed line
# of this diff, or a mutant off those lines that gremlins did not skip, means that the report does not match the diff.
jq -r --rawfile changed "$exitdir/changed" '
	($changed | split("\n") | map(select(. != "") | {(.): true}) | add // {}) as $lines
	| [.files[]? | .file_name as $file | .mutations[]? | ($lines["\($file) \(.line)"] == true or $lines["\($file) *"] == true) as $changed
		| select(($changed and .status == "SKIPPED") or ((($changed) | not) and .status != "SKIPPED")) | "\($file):\(.line)"]
	| unique | .[]' "$report" >"$exitdir/mismatch" || { echo "mutation-pr: the gremlins report is not readable"; exit 1; }
if [ -s "$exitdir/mismatch" ]; then
	echo "mutation-pr: the gremlins report does not match the diff against $base: it skips a mutant on a changed line, or keeps one off the changed lines, at $(paste -sd ' ' "$exitdir/mismatch")"
	exit 1
fi

counts=$(jq -r '[.files[]?.mutations[]?.status] | [length, (map(select(. != "SKIPPED")) | length), (map(select(. == "KILLED")) | length), (map(select(. == "LIVED")) | length), (map(select(. == "TIMED OUT")) | length), (map(select(. == "ERRORED")) | length), (map(select(IN("KILLED", "TIMED OUT", "NOT COVERED", "NOT VIABLE", "SKIPPED") | not)) | length)] | @tsv' "$report") || { echo "mutation-pr: the gremlins report is not readable"; exit 1; }
total=$(echo "$counts" | cut -f1)
candidates=$(echo "$counts" | cut -f2)
killed=$(echo "$counts" | cut -f3)
lived=$(echo "$counts" | cut -f4)
timed=$(echo "$counts" | cut -f5)
errored=$(echo "$counts" | cut -f6)
open=$(echo "$counts" | cut -f7)
applied=$((killed + lived + timed))

# "No candidate" is the only result line of its run. A reader of the job log takes a counts line with applied=0 as a
# failed run, so this path prints no counts line.
if [ "$total" -gt 0 ] && [ "$candidates" -eq 0 ]; then
	echo "mutation-pr: no candidate: no changed line of $(paste -sd ' ' "$exitdir/gofiles") holds an operator that gremlins mutates; the report marks all $total mutant(s) of the changed folders skipped"
	echo "$none_lived"
	exit 0
fi
echo "mutation-pr: applied=$applied killed=$killed lived=$lived timed_out=$timed"

# A run error line for each ERRORED mutant, at most 50. A run where every mutant ended ERRORED also prints them.
print_run_errors() {
	jq -r '[.files[]? | .file_name as $file | .mutations[]? | select(.status == "ERRORED") | "\($file):\(.line) \(.type)"] | .[:50] | .[] | "mutation-pr: run error " + . + ": the test run of this mutant reached no verdict"' "$report" || { echo "mutation-pr: the gremlins report is not readable"; exit 1; }
}

# Name each mutant that is not judged. The reason is the time limit, or that each of them has failed tests that pass without the others.
jq -r '.files[]? | .file_name as $file | .mutations[]? | select(.status == "NOT JUDGED") | "mutation-pr: not judged \($file):\(.line) \(.type)"' "$report" >"$exitdir/unjudged" || { echo "mutation-pr: the gremlins report is not readable"; exit 1; }
if [ -s "$exitdir/unjudged" ]; then
	cat "$exitdir/unjudged"
	export "unjudged=$(grep -c . "$exitdir/unjudged") of $candidates mutant(s) not judged"
	if [ "$(grep -c . "$exitdir/beside")" = "$(grep -c . "$exitdir/unjudged")" ]; then
		no_verdict "tests of internal/flow fail beside other tests and pass without them, with $unjudged"
	fi
	over_limit "in the runs of every test of internal/flow, with $unjudged"
fi

if [ "$total" -eq 0 ]; then
	echo "mutation-pr: the gremlins report holds no mutant"
	echo "$none_lived"
	exit 1
fi

if [ "$applied" -eq 0 ]; then
	print_run_errors
	echo "mutation-pr: no mutant was applied. Check that the diff against $base touches covered Go code."
	echo "$none_lived"
	exit 1
fi
# The run passes only here, and only when each mutant has a status that is no open question: "open" counts all others.
if [ "$open" -eq 0 ]; then
	echo "$none_lived"
	exit 0
fi

# print_lived gives two lines for each lived mutant. The remediation workflow keeps the lines with the prefix "finding: ",
# as "finding: path:line: text". The workflow checks the marker lines "mutation-pr: lived path:line TYPE" against the end
# marker, so a cut log is refused. A lived mutant gives a non-zero exit code, and the workflow refuses a lived mutant at exit code 0.
# The check above proved that every mutant that gremlins did not skip is on a changed line, so each lived mutant is in the diff.
#
# An ERRORED mutant reached no verdict, so it is an error of the run and no weak test.
print_lived
print_run_errors
printed=$lived
[ "$printed" -le 50 ] || printed=50
if [ "$lived" -gt 0 ]; then
	echo "mutation-pr: $lived mutant(s) lived, $printed finding line(s) printed. Kill each one with a test."
fi
if [ "$errored" -gt 0 ]; then
	echo "mutation-pr: $errored mutant(s) reached no verdict. That is an error of the run, not a weak test: read the run error lines."
fi
echo "mutation-pr: end count=$lived printed=$printed"
exit 1
