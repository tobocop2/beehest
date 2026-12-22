#!/bin/sh
# The split of the flow tests into shards by recorded time. The Makefile calls it.
#
#   flow-shards.sh assign <list> <times> <count>
#       Print "<test> <shard>" for each test of <list>. A test with a recorded time in <times> goes first, longest first and then
#       by name. A test with none goes after them, by name, and counts as the mean recorded time of the listed tests (a line for a test that is no longer listed is ignored). Each test goes to the shard
#       with the least planned time, the lowest shard number on a tie. A missing <times> file means that no test has a time.
#   flow-shards.sh times <list> <times> <report>...
#       Write <times> from the JUnit reports of one run: a line "<seconds> <test>" for each top-level test, sorted by name.
#       It writes nothing when a test of <list> has no time in the reports, so a run that did not finish cannot shrink the file.
#   flow-shards.sh add <list> <times> <report>...
#       Write the missing lines of <times> from the JUnit reports of a run: a line for each test of <list> that has no line in <times>.
#       The file stays sorted by name and a line that exists stays as it is. It writes nothing when a test with no line has no time in
#       the reports, and it writes nothing when <times> is not sorted by name (the message names the first row out of order). The result
#       ends with one newline. A missing <times> file means that no test has a line. A test that a report marks as skipped gets no line,
#       because it did not run: the message names each such test on stderr, and the other lines are still written.
#   flow-shards.sh check <list> <times>
#       Fail when a test of <list> has no line in <times>, whatever its time. The check reads no time of a run, so it gives the same answer
#       at any load of the host. It compares no shard time with a plan: the go test timeout of the Makefile is the one limit on the time
#       of a shard.
#   flow-shards.sh share <report> <label> <timeout>
#       Print the time of the package in the JUnit report of one run, named <label>, and its share of <timeout>, a go test duration such
#       as 18m. Above two thirds of <timeout>, print a warning too. It never fails on the time.
#
# The cost of a top-level test is the larger of its own time and the sum of its direct subtests: a parent whose subtests call
# t.Parallel reports no time of its own. All sums run in whole hundredths of a second, so every machine computes the same shards.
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
			else if (n == 2) kid[FILENAME " " p[1]] += t
		}
		/<skipped/ && cur != "" { curskip = 1 }
		/<\/testcase>/ { finish() }
		END {
			finish()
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
	unsorted=$(awk 'NF { if (seen && $2 < prev) { print $2; exit } prev = $2; seen = 1 }' "$have")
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
	list=$1; times=$2
	[ -f "$times" ] || times=/dev/null
	readable "$list"
	missing=$(awk 'FILENAME == ARGV[1] { have[$2] = 1; next } !($1 in have) { print "  " $1 }' "$times" "$list")
	if [ -n "$missing" ]; then
		echo "make test: these flow tests have no recorded time in $times:" >&2
		echo "$missing" >&2
		echo "Run make test-times-new, and commit scripts/flow-test-times.txt. See docs/testing.md" >&2
		exit 1
	fi
}

cmd_share() {
	readable "$1"
	awk -v label="$2" -v limit="$3" '
		/^[ \t]*<testsuite / && match($0, / time="[0-9.]+"/) { seconds += substr($0, RSTART + 7, RLENGTH - 8) }
		END {
			rest = limit
			while (match(rest, /^[0-9]+[hms]/)) {
				n = substr(rest, 1, RLENGTH - 1); u = substr(rest, RLENGTH, 1)
				all += n * (u == "h" ? 3600 : u == "m" ? 60 : 1)
				rest = substr(rest, RLENGTH + 1)
			}
			if (all == 0 || rest != "") { print "flow-shards: cannot read the duration " limit; exit 0 }
			printf "flow-shards: %s ran %d s, %d%% of the %s limit\n", label, seconds, seconds * 100 / all, limit
			if (seconds * 3 > all * 2) printf "::warning::flow-shards: %s is above two thirds of the %s limit. Divide the tests further in ci.yaml.\n", label, limit
		}
	' "$1"
}

usage() {
	echo "usage: flow-shards.sh assign <list> <times> <count> | times <list> <times> <report>... | add <list> <times> <report>... | check <list> <times> | share <report> <label> <timeout>" >&2
	exit 2
}

cmd=${1:-}
if [ "$#" -gt 0 ]; then shift; fi
case $cmd in
assign) [ "$#" -eq 3 ] || usage; cmd_assign "$@" ;;
times) [ "$#" -ge 3 ] || usage; cmd_times "$@" ;;
add) [ "$#" -ge 3 ] || usage; cmd_add "$@" ;;
check) [ "$#" -eq 2 ] || usage; cmd_check "$@" ;;
share) [ "$#" -eq 3 ] || usage; cmd_share "$@" ;;
*) usage ;;
esac
