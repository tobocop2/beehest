#!/bin/sh
# usage: sh examples/selfdrive/scripts/item-gate.sh
# The gate of one item of beehest's own repository. It runs in the clone of the candidate head, and it judges only what the head changes:
#   - make liter-llm-native, go vet, make format-check, make lint and the secret scan, for the whole module;
#   - the tests of scan-tests.tsv, always. They read the source, the documents or a golden list, so a change in one package can make a test of another red;
#   - the tests of each package that holds a changed file. A changed .star file or a changed file in docs/ adds ./exampletest.
#     A changed file of an example folder adds the folder of the same name below exampletest/, which holds its tests;
#     A changed Go file, module file, file in examples/, recording of an agent or file in internal/ or cmd/ outside testdata adds ./cmd/beehest, whose end-to-end scripts run the built program.
#     Its tests run in eight parts, one after the other, because one run of all of them passes the time limit of a run on a small host;
#   - for a package of HEAVY, only the tests that the changed test files name;
#   - the end-to-end scripts that changed, when ./cmd/beehest does not run;
#   - for a changed file in scripts/ or .github/workflows/, the script <name>-test.sh, and the tests and end-to-end scripts that name the file.
# The full suite and the coverage gate run once for the batch: vars.round.union_gate of the project file.
#
# A head that changes a non-test Go file of a HEAVY package and no test file of it fails: the script cannot name the tests that judge it.
# make liter-llm-native, go vet, make format-check, make lint and the secret scan are the checks before the tests. Each of them runs, also after a red one.
# When one is red, the gate ends as failed before the first test step, and a line names the steps that did not run. A red test step lets the later test steps run.
# Each step prints the line "STEP_RESULT name=<step> rc=<code>". A line that starts with "note " names a test or a step that did not run here.
# go test passes a test that skips, so the last line also counts the skipped tests.
# The output of a red run ends with the last bytes of each failed step again: beehest keeps only the end of a long output, and the fix agent reads that.
# It ends with the names of the failed tests and make targets, which the output of a later part can push out of those last bytes.
#
# Environment:
#   BEEHEST_BASE_SHA   the base commit. Empty for a head with no single base, such as a sync with the trunk: the script then runs make check.
#   GO_TEST_TIMEOUT    the time limit of a test run of make check. Empty keeps the value of the Makefile.
#   GO_TEST_P          the number of test packages that run at once. Empty keeps the Go default.
#
# Exit code: 0 when every step passed, else 1.
# shellcheck disable=SC2086 # the lists of packages, scripts and names are words with no space
set -eu
export LC_ALL=C

# HEAVY are the packages whose whole test run takes too long for one item.
HEAVY='internal/flow'
# SCANS has one line for each package: the package, a tab and the tests, as names or patterns with | between them.
SCANS=examples/selfdrive/scripts/scan-tests.tsv
E2E=cmd/beehest/testdata/e2e
REPORTS=reports
# FAILED_BYTES is the output of the failed steps that a red run prints again, shared between them. It stays under the bytes that beehest keeps of a step.
FAILED_BYTES=12000
# FAILED_NAMES_BYTES is the list of the failed tests after it, with the same bound in view.
FAILED_NAMES_BYTES=2000

cd "$(git rev-parse --show-toplevel)"

if [ -z "${BEEHEST_BASE_SHA:-}" ]; then
	echo "note the gate has no base commit, so it runs the full gate"
	exec make check
fi

merge_base=$(git merge-base HEAD "$BEEHEST_BASE_SHA") || { echo "error the head shares no history with the base commit $BEEHEST_BASE_SHA"; exit 1; }

mkdir -p "$REPORTS"
failed=
runs=0
skipped=0
# red holds the checks before the tests that failed. While it holds a name, no step runs, and held keeps the name of each step.
red=
held=

# step <name> <command>...: run the command, keep a copy of its output, and record its result. A pipe has the exit code of tee, so the code goes through a file.
# The file starts as a failure: a shell that is killed before it writes the code leaves no code of an earlier step.
step() {
	name=$1
	shift
	if [ -n "$red" ]; then
		held="$held $name"
		return 0
	fi
	echo "== $name: $*"
	echo 1 >"$REPORTS/step.rc"
	{
		rc=0
		"$@" 2>&1 || rc=$?
		echo "$rc" >"$REPORTS/step.rc"
	} | tee "$REPORTS/step-$name.log"
	rc=$(cat "$REPORTS/step.rc")
	echo "STEP_RESULT name=$name rc=$rc"
	[ "$rc" -eq 0 ] || failed="$failed $name"
}

# refuse <name> <reason>: record a check of this script that failed.
refuse() {
	echo "error $2" | tee "$REPORTS/step-$1.log"
	failed="$failed $1"
}

# print_failed <name>...: print the end of the output of each failed step, and say when the start is cut. The awk program removes the rest of a character that the cut went through.
print_failed() {
	room=$((FAILED_BYTES / $#))
	for name in "$@"; do
		log=$REPORTS/step-$name.log
		echo "== failed: $name =="
		[ "$(wc -c <"$log")" -le "$room" ] || echo "The start of this output is cut. The last $room bytes are:"
		tail -c "$room" "$log" | awk 'NR == 1 { sub(/^[\200-\277]+/, "") } { print }'
		echo
	done
}

# failed_names <name>...: print the line of each failed test and failed make target of the failed steps, up to FAILED_NAMES_BYTES.
failed_names() {
	for name in "$@"; do
		grep -a -E '^(=== FAIL: |make(\[[0-9]+\])?: \*\*\* )' "$REPORTS/step-$name.log" || true
	done | awk -v max="$FAILED_NAMES_BYTES" 'NR == 1 { print "== failed tests and make targets ==" } { size += length($0) + 1 } size <= max { print } END { if (size > max) print "The list of failed tests is cut." }'
}

# skips <report>...: name and count each test that the JUnit reports show as skipped. absent holds the names of the last report.
skips() {
	# A report of an earlier gate in this folder says nothing about this run.
	[ -z "$red" ] || return 0
	absent=
	for report in "$@"; do
		[ -e "$report" ] || continue
		absent=$(awk '/<testcase /{ name = $0; sub(/.* name="/, "", name); sub(/".*/, "", name) } /<skipped/{ print name }' "$report")
		for test in $absent; do
			echo "note $test skipped on this host"
			skipped=$((skipped + 1))
		done
	done
}

# tests <name> <argument>...: run go test with one JUnit report and the flags of make test.
tests() {
	name=$1
	shift
	runs=$((runs + 1))
	step "$name" gotestsum --format standard-quiet --junitfile "$REPORTS/junit-item-$runs.xml" -- -race -gcflags='modernc.org/...=-d=checkptr=0' -count=1 -timeout 18m ${GO_TEST_P:+-p "$GO_TEST_P"} "$@"
	skips "$REPORTS/junit-item-$runs.xml"
}

# named <name> <tests> <argument>...: run the named tests, and read in the report that they ran. go test passes when -run matches no test, and when each test skips.
named() {
	wanted=$2
	name=$1
	shift 2
	tests "$name" "$@"
	[ -z "$red" ] || return 0
	ran=
	for test in $wanted; do
		if ! grep -qs " name=\"$test\"" "$REPORTS/junit-item-$runs.xml"; then
			echo "note $test did not run here. A build tag or a file name can keep it for another system"
		elif ! printf '%s\n' "$absent" | grep -qxF "$test"; then
			ran=yes
		fi
	done
	if [ -z "$ran" ]; then
		refuse "$name-ran-no-test" "no test of $name ran, so no test here judges the change. Add a test that runs on this host.${absent:+ Skipped here: $(printf '%s\n' "$absent" | paste -s -d ' ' -)}"
	fi
}

# lines <text>...: print each word on its own line, sorted, with no repeat.
lines() { printf '%s\n' "$@" | sed '/^$/d' | sort -u; }

# joined: read lines and print them as one alternation for -run.
joined() { paste -s -d '|' -; }

# package_of <file>: print the nearest folder above the file that is a Go package. A testdata folder is no package. A file with no package prints nothing.
package_of() {
	dir=$(dirname "$1")
	while [ "$dir" != . ]; do
		case /$dir/ in
		*/testdata/*) ;;
		*)
			for file in "$dir"/*.go; do
				if [ -e "$file" ]; then
					echo "$dir"
					return
				fi
			done
			;;
		esac
		dir=$(dirname "$dir")
	done
}

# is_heavy <package>
is_heavy() {
	case " $HEAVY " in
	*" $1 "*) return 0 ;;
	esac
	return 1
}

# test_names: read test files and print the names of their top-level tests. TestScripts runs every end-to-end script, so it never counts as one test.
test_names() {
	while read -r file; do
		sed -nE 's/^func ((Test|Example|Fuzz)[A-Za-z0-9_]*)\(.*/\1/p' "$file"
	done | grep -vx -e TestScripts -e TestMain | sort -u || true
}

# core.quotePath=false keeps a name with a letter outside ASCII as it is.
changed=$(git -c core.quotePath=false diff --name-only --no-renames "$merge_base" HEAD)
kept=$(git -c core.quotePath=false diff --name-only --no-renames --diff-filter=d "$merge_base" HEAD)

packages=
scripts=
e2e=

while read -r file; do
	case $file in
	'') continue ;;
	"$E2E"/*.txt)
		[ ! -e "$file" ] || e2e="$e2e $(basename "$file" .txt)"
		continue
		;;
	scripts/* | .github/workflows/*)
		base=$(basename "$file")
		stem=scripts/$(basename "$file" .sh)
		found=
		case $file in
		*-test.sh) own=$file ;;
		*) own=$stem-test.sh ;;
		esac
		if [ -e "$own" ]; then
			scripts="$scripts $own"
			found=yes
		fi
		for script in $(grep -lF "$file" "$E2E"/*.txt || true); do
			e2e="$e2e $(basename "$script" .txt)"
			found=yes
		done
		for test in $(git grep -lF "$base" -- '*_test.go' || true); do
			package=$(package_of "$test")
			if is_heavy "$package"; then
				echo "note $test names $file. The batch gate runs it"
			else
				packages="$packages $package"
				found=yes
			fi
		done
		[ -n "$found" ] || echo "note no test names $file"
		;;
	*)
		packages="$packages $(package_of "$file")"
		;;
	esac
	case $file in
	examples/remediation/tools/*.go) ;;
	examples/*) packages="$packages $(package_of "exampletest/${file#examples/}")" ;;
	esac
	case $file in
	docs/* | *.star) packages="$packages exampletest" ;;
	esac
	case $file in
	*.go | go.mod | go.sum | examples/*) packages="$packages cmd/beehest" ;;
	# Tests of cmd/beehest read the recordings of the agents.
	internal/agent/*/testdata/*) packages="$packages cmd/beehest" ;;
	*/testdata/*) ;;
	# The program embeds texts, templates and library files of these folders.
	internal/* | cmd/*) packages="$packages cmd/beehest" ;;
	esac
done <<EOF
$changed
EOF

step native make liter-llm-native
step vet go vet ./...
step format make format-check
step lint make lint
step secrets sh scripts/secret-scan.sh
# The tests take most of the time of the gate, so a red check ends it before them.
red=$failed

light=
command=
for package in $(lines $packages); do
	if [ "$package" = cmd/beehest ]; then
		command=' ./cmd/beehest'
		continue
	fi

	if ! is_heavy "$package"; then
		light="$light ./$package"
		continue
	fi

	source=$(printf '%s\n' "$changed" | grep "^$package/[^/]*\.go$" | grep -v '_test\.go$' || true)
	names=$(printf '%s\n' "$kept" | grep "^$package/[^/]*_test\.go$" | test_names)
	if [ -n "$names" ]; then
		named "named-$(basename "$package")" "$names" -run "^($(printf '%s\n' "$names" | joined))\$" "./$package"
	elif [ -n "$source" ]; then
		refuse "named-$(basename "$package")" "$package changes and no test file of it changes, so no test here judges the change. Add or change a test in $package that fails at the base."
	else
		echo "note $package changes only in files that hold no test, such as a helper or data. The batch gate runs its tests"
	fi
done

tab=$(printf '\t')
rows=0
# The last line counts also when no newline ends it.
while IFS=$tab read -r package patterns <&3 || [ -n "$package" ]; do
	[ -n "$package" ] || continue
	rows=$((rows + 1))
	case "$light$command " in
	*" $package "*) ;;
	*) tests "scan-$(printf '%s' "${package#./}" | tr / -)" -run "^($patterns)\$" "$package" ;;
	esac
done 3<"$SCANS"
if [ "$rows" -eq 0 ]; then
	refuse scan-list "the scan list $SCANS holds no row, so no scan test ran"
fi

if [ -n "$light" ]; then
	tests packages $light
fi

if [ -n "$command" ]; then
	e2e=
	step command make -k test-run-cmd-1 test-run-cmd-2 test-run-cmd-3 test-run-cmd-4 test-run-cmd-5 test-run-cmd-6 test-run-cmd-7 test-run-cmd-8 CMD_SHARD_COUNT=8 GO_TEST_TIMEOUT=18m GO_TEST_PROCS_HEAVY="$(getconf _NPROCESSORS_ONLN)"
	skips "$REPORTS"/junit-cmd-[1-8].xml
fi

if [ -n "$e2e" ]; then
	named e2e "$(lines $e2e | sed 's,^,TestScripts/,')" -run "^TestScripts\$/^($(lines $e2e | joined))\$" ./cmd/beehest
fi

case " $(lines $packages | tr '\n' ' ') " in
*' internal/flow '*)
	# A new flow test needs its recorded time, or make test of the batch fails.
	step flow-list sh -c 'go test -race -list ".*" ./internal/flow | grep -E "^(Test|Example|Fuzz)" > test-flow-list.log'
	step flow-times sh scripts/flow-shards.sh check test-flow-list.log scripts/flow-test-times.txt internal/flow
	;;
esac

for script in $(lines $scripts); do
	if [ "$script" = scripts/casefold-test.sh ]; then
		echo "note $script needs root. CI runs it"
		continue
	fi
	step "$(basename "$script" .sh)" sh "$script"
done

count=
[ "$skipped" -eq 0 ] || count=" (skipped on this host: $skipped)"

if [ -n "$failed" ]; then
	print_failed $failed
	failed_names $failed
	[ -z "$held" ] || echo "note no test ran, because a check before the tests is red. The steps that did not run:$held"
	echo "item-gate: failed:$failed$count"
	exit 1
fi

echo "item-gate: passed$count"
