#!/bin/sh
# The split of the flow tests into shards by recorded time. The Makefile calls it.
#
#   flow-shards.sh assign <list> <times> <count>
#       Print "<test> <shard>" for each test of <list>. A test with a recorded time in <times> goes first, longest first and then
#       by name. A test with none goes after them, by name, and counts as the mean recorded time of the listed tests (a line for a test that is no longer listed is ignored). Each test goes to the shard
#       with the least planned time, the lowest shard number on a tie. A test with a time of 0 adds nothing to a shard, so these tests go
#       to the shards in turn. A missing <times> file means that no test has a time.
#   flow-shards.sh times <list> <times> <report>...
#       Write <times> from the JUnit reports of one run: a line "<seconds> <test>" for each top-level test, sorted by name.
#       It writes nothing when a test of <list> has no time in the reports, so a run that did not finish cannot shrink the file.
#   flow-shards.sh add <list> <times> <report>...
#       Write the missing lines of <times> from the JUnit reports of a run: a line for each test of <list> that has no line in <times>.
#       The file stays sorted by name and a line that exists stays as it is. It writes nothing when a test with no line has no time in
#       the reports, and it writes nothing when <times> is not sorted by name (the message names the first row out of order). The result
#       ends with one newline. A missing <times> file means that no test has a line. A test that a report marks as skipped gets no line,
#       because it did not run: the message names each such test on stderr, and the other lines are still written.
#   flow-shards.sh check <list> <times> <folder>
#       Fail when a test of <list> has no line in <times>, whatever its time, when <times> is not sorted by name, and when a line names
#       no test: a name that is not in <list> and that no *_test.go file of <folder> declares. A file of another system declares its tests
#       too. The check reads no time of a run, so it gives the same answer at any load of the host. It compares no shard time with a plan:
#       the go test timeout of the Makefile is the one limit on the time of a shard.
#   flow-shards.sh ci <times> <timeout> <parts>
#       Print the split of CI for the tests of <times>: a line "shards=<n>" and a line "slices=<JSON list>". <n> is the smallest multiple of
#       three at which no shard is planned above 75 percent of <timeout>. A job runs three shards, or one of the <parts> parts of the
#       command tests, and the list has a slice "<job>/<jobs>" for each job. It fails when no number up to 300 is enough.
#   flow-shards.sh share <report> <label> <timeout>
#       Print the time of the package in the JUnit report of one run, named <label>, and its share of <timeout>, a go test duration such
#       as 18m. Above two thirds of <timeout>, print a warning too. It never fails on the time.
#
# The cost of a top-level test is the larger of its own time and the sum of its lowest subtests, those with no subtest of their own: a
# parent whose subtests call t.Parallel reports no time of its own. All sums run in whole hundredths of a second, so every machine computes the same shards.
set -eu
export LC_ALL=C

# costs <mode> <report>...: "<report> <test> <hundredths of a second>" for each top-level test of each report. A test that a report marks as
# skipped did not run, so its time says nothing. Mode "keep" lists it like any test, "drop" leaves it out, and "only" lists nothing else.
costs() {
	mode=$1; shift
	awk -v mode="$mode" '
		function attr(line, key) {
			if (!match(line, " " key "=\"[^\"]*\"")) return ""
			return substr(line, RSTART + length(key) + 3, RLENGTH - length(key) - 4)
		}
		# finish: record the open top-level case. A case that ran sets the time of its test, and a skipped case sets it only when no case ran.
		function finish() {
			if (cur == "") return
			if (curskip) { sk[cur] = 1; if (!(cur in ran)) own[cur] = curt }
			else { ran[cur] = 1; own[cur] = curt }
			cur = ""
		}
		FNR == 1 { finish() }
		/^[ \t]*<testcase / {
			name = attr($0, "name"); t = int(attr($0, "time") * 100 + 0.5)
			if (name !~ /^(Test|Example|Fuzz)/) next
			n = split(name, p, "/")
			if (n == 1) {
				cur = FILENAME " " name; curt = t; curskip = ($0 ~ /<skipped/)
				if ($0 ~ /<\/testcase>[ \t]*$|\/>[ \t]*$/) finish()
			}
			else {
				leaf[FILENAME " " name] += t
				above = FILENAME " " p[1]
				for (i = 2; i < n; i++) { above = above "/" p[i]; parent[above] = 1 }
			}
		}
		/<skipped/ && cur != "" { curskip = 1 }
		/<\/testcase>/ { finish() }
		END {
			finish()
			for (x in leaf) {
				if (x in parent) continue
				# A report is named by a path, so the test name starts after the last space, and its top-level name ends at the first "/".
				match(x, / [^ ]*$/); name = substr(x, RSTART + 1); sub(/\/.*/, "", name)
				kid[substr(x, 1, RSTART) name] += leaf[x]
			}
			for (x in own) {
				idle = (x in sk) && !(x in ran)
				if (mode == "drop" && idle) continue
				if (mode == "only" && !idle) continue
				c = own[x]; if (kid[x] > c) c = kid[x]; print x, c
			}
		}
	' "$@"
}

# readable <file>...: stop with the name of a file that cannot be read.
readable() {
	for f in "$@"; do
		[ -r "$f" ] || { echo "flow-shards: cannot read $f" >&2; exit 1; }
	done
}

cmd_assign() {
	list=$1; times=$2; count=$3
	[ -f "$times" ] || times=/dev/null
	readable "$list"
	mean=$(awk '
		FILENAME == ARGV[1] { c[$2] = int($1 * 100 + 0.5); next }
		($1 in c) { sum += c[$1]; n++ }
		END { printf "%d", n ? int(sum / n) : 100 }
	' "$times" "$list")
	awk '
		FILENAME == ARGV[1] { c[$2] = int($1 * 100 + 0.5); next }
		{ if ($1 in c) printf "0 %015d %s\n", 100000000 - c[$1], $1; else printf "1 000000000000000 %s\n", $1 }
	' "$times" "$list" | sort -k1,1n -k2,2 -k3,3 | awk -v k="$count" -v mean="$mean" '
		FILENAME == ARGV[1] { c[$2] = int($1 * 100 + 0.5); next }
		{
			w = ($3 in c) ? c[$3] : mean; b = 1
			if (w == 0) { print $3, zeros++ % k + 1; next }
			for (s = 2; s <= k; s++) if (load[s] < load[b]) b = s
			load[b] += w; print $3, b
		}
	' "$times" -
}

# rows <mode> <report>...: "<seconds> <test>" for each top-level test of the reports, with the largest time of a test that two reports hold, sorted by name.
# The mode is the one of costs.
rows() {
	mode=$1; shift
	costs "$mode" "$@" | awk '{ if (!($2 in c) || $3 > c[$2]) c[$2] = $3 } END { for (x in c) printf "%d.%02d %s\n", int(c[x] / 100), c[x] % 100, x }' | sort -k2,2
}

cmd_times() {
	list=$1; out=$2; shift 2
	readable "$list" "$@"
	new=$(rows keep "$@")
	missing=$({ printf '%s\n' "$new"; echo "--"; cat "$list"; } | awk '/^--$/ { inlist = 1; next } !inlist { have[$2] = 1; next } !($1 in have) { print $1 }')
	if [ -n "$missing" ]; then
		echo "flow-shards: the reports hold no time for these listed tests, so $out stays as it is. Run make test to the end first:" >&2
		echo "$missing" | head -5 | sed 's/^/  /' >&2
		exit 1
	fi
	printf '%s\n' "$new" > "$out"
}

# first_unsorted <times>: the name of the first row that comes after a larger name.
first_unsorted() {
	awk 'NF { if (seen && $2 < prev) { print $2; exit } prev = $2; seen = 1 }' "$1"
}

cmd_add() {
	list=$1; out=$2; shift 2
	readable "$list" "$@"
	have=$out
	[ -f "$have" ] || have=/dev/null
	todo=$(awk 'FILENAME == ARGV[1] { has[$2] = 1; next } !($1 in has) { print $1 }' "$have" "$list")
	[ -n "$todo" ] || return 0
	fresh=$({ printf '%s\n' "$todo"; echo "--"; rows drop "$@"; } | awk '/^--$/ { inrows = 1; next } !inrows { want[$1] = 1; next } $2 in want')
	unrun=$({ printf '%s\n' "$fresh"; echo "--"; printf '%s\n' "$todo"; } | awk '/^--$/ { inlist = 1; next } !inlist { got[$2] = 1; next } !($1 in got) { print $1 }')
	skipped=$({ costs only "$@"; echo "--"; printf '%s\n' "$unrun"; } | awk '/^--$/ { inlist = 1; next } !inlist { idle[$2] = 1; next } NF && ($1 in idle) && !($1 in seen) { seen[$1] = 1; print $1 }' | sort)
	missing=$({ printf '%s\n' "$unrun"; echo "--"; printf '%s\n' "$skipped"; } | awk '/^--$/ { inskips = 1; next } !inskips { if (NF) order[++n] = $1; next } { skip[$1] = 1 } END { for (i = 1; i <= n; i++) if (!(order[i] in skip)) print order[i] }')
	if [ -n "$missing" ]; then
		echo "flow-shards: the reports hold no time for these tests with no line, so $out stays as it is. Run these tests to the end first:" >&2
		echo "$missing" | head -5 | sed 's/^/  /' >&2
		exit 1
	fi
	unsorted=$(first_unsorted "$have")
	if [ -n "$unsorted" ]; then
		echo "flow-shards: $out is not sorted by name: $unsorted comes after a larger name, so $out stays as it is. Sort the file, then run add again." >&2
		exit 1
	fi
	if [ -n "$skipped" ]; then
		echo "flow-shards: these tests were skipped, so $out gets no line for them. Run them where they do not skip, then run add again:" >&2
		echo "$skipped" | head -5 | sed 's/^/  /' >&2
		more=$(echo "$skipped" | awk 'END { print NR - 5 }')
		[ "$more" -le 0 ] || echo "  and $more more" >&2
	fi
	[ -n "$fresh" ] || return 0
	merged=$({ awk '1' "$have"; printf '%s\n' "$fresh"; } | sort -k2,2)
	printf '%s\n' "$merged" > "$out"
}

cmd_check() {
	list=$1; times=$2; folder=$3
	[ -f "$times" ] || times=/dev/null
	readable "$list"
	missing=$(awk 'FILENAME == ARGV[1] { have[$2] = 1; next } !($1 in have) { print "  " $1 }' "$times" "$list")
	if [ -n "$missing" ]; then
		echo "make test: these flow tests have no recorded time in $times:" >&2
		echo "$missing" >&2
		echo "Run make test-times-new, and commit scripts/flow-test-times.txt. See docs/testing.md" >&2
		exit 1
	fi
	unsorted=$(first_unsorted "$times")
	if [ -n "$unsorted" ]; then
		echo "make test: $times is not sorted by name: $unsorted comes after a larger name. Sort the file by its second column." >&2
		exit 1
	fi
	unlisted=$(awk 'FILENAME == ARGV[1] { listed[$1] = 1; next } NF && !($2 in listed) { print $2 }' "$list" "$times")
	[ -n "$unlisted" ] || return 0
	gone=$({ cat "$folder"/*_test.go | sed -nE 's/^func ((Test|Example|Fuzz)[^([]*)\(.*/\1/p'; echo "--"; printf '%s\n' "$unlisted"; } |
		awk '/^--$/ { rows = 1; next } !rows { declared[$1] = 1; next } !($1 in declared) { print "  " $1 }')
	if [ -n "$gone" ]; then
		echo "make test: these lines of $times name no test of $folder:" >&2
		echo "$gone" >&2
		echo "Delete each line, or give it the new name of its test." >&2
		exit 1
	fi
}

# seconds_of <duration>: the seconds of a go test duration such as 18m or 1h10m. It fails on any other text.
seconds_of() {
	awk -v rest="$1" 'BEGIN {
		while (match(rest, /^[0-9]+[hms]/)) {
			n = substr(rest, 1, RLENGTH - 1); u = substr(rest, RLENGTH, 1)
			all += n * (u == "h" ? 3600 : u == "m" ? 60 : 1)
			rest = substr(rest, RLENGTH + 1)
		}
		if (all == 0 || rest != "") exit 1
		print all
	}'
}

cmd_ci() {
	times=$1; timeout=$2; parts=$3
	readable "$times"
	seconds=$(seconds_of "$timeout") || { echo "flow-shards: cannot read the duration $timeout" >&2; exit 1; }
	names=$(mktemp "${TMPDIR:-/tmp}/flow-shards.XXXXXX")
	trap 'rm -f "$names"' EXIT
	awk 'NF { print $2 }' "$times" >"$names"
	[ -s "$names" ] || { echo "flow-shards: $times holds no test" >&2; exit 1; }
	shards=3
	# The limit is 75 percent of the timeout in hundredths of a second: a shard on the runner takes about 10 percent more than its plan.
	while :; do
		over=$(cmd_assign "$names" "$times" "$shards" | awk -v limit="$((seconds * 75))" '
			FILENAME == ARGV[1] { c[$2] = int($1 * 100 + 0.5); next }
			{ load[$2] += c[$1] }
			END { for (s in load) if (load[s] > limit) { print s; exit } }
		' "$times" -)
		[ -n "$over" ] || break
		shards=$((shards + 3))
		[ "$shards" -le 300 ] || { echo "flow-shards: 300 shards are not enough for 75 percent of $timeout: one test of $times takes longer. Split it." >&2; exit 1; }
	done
	awk -v shards="$shards" -v parts="$parts" 'BEGIN {
		jobs = parts + shards / 3
		for (j = 1; j <= jobs; j++) list = list (j > 1 ? "," : "") "\"" j "/" jobs "\""
		print "shards=" shards
		print "slices=[" list "]"
	}'
}

cmd_share() {
	readable "$1"
	all=$(seconds_of "$3") || { echo "flow-shards: cannot read the duration $3"; return 0; }
	awk -v label="$2" -v limit="$3" -v all="$all" '
		/^[ \t]*<testsuite / && match($0, / time="[0-9.]+"/) { seconds += substr($0, RSTART + 7, RLENGTH - 8) }
		END {
			printf "flow-shards: %s ran %d s, %d%% of the %s limit\n", label, seconds, seconds * 100 / all, limit
			if (seconds * 3 > all * 2) printf "::warning::flow-shards: %s is above two thirds of the %s limit. Divide the tests further in ci.yaml.\n", label, limit
		}
	' "$1"
}

usage() {
	echo "usage: flow-shards.sh assign <list> <times> <count> | times <list> <times> <report>... | add <list> <times> <report>... | check <list> <times> <folder> | ci <times> <timeout> <parts> | share <report> <label> <timeout>" >&2
	exit 2
}

cmd=${1:-}
if [ "$#" -gt 0 ]; then shift; fi
case $cmd in
assign) [ "$#" -eq 3 ] || usage; cmd_assign "$@" ;;
times) [ "$#" -ge 3 ] || usage; cmd_times "$@" ;;
add) [ "$#" -ge 3 ] || usage; cmd_add "$@" ;;
check) [ "$#" -eq 3 ] || usage; cmd_check "$@" ;;
ci) [ "$#" -eq 3 ] || usage; cmd_ci "$@" ;;
share) [ "$#" -eq 3 ] || usage; cmd_share "$@" ;;
*) usage ;;
esac
