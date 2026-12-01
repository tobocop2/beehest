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
#   flow-shards.sh check <times> <margin> <slow> <report>...
#       Fail when a test that ran <slow> seconds or more has no line in <times>, or when the tests of one report took more than <margin>
#       percent over the planned time of the run, at the load of the run. The planned time of a report is the sum of the recorded times of
#       the tests that ran in it, and the planned time of the run is the mean over the reports that have one. The load is the median over
#       those reports of the measured time divided by the planned time, and never below 1. A report with no planned time is left out of
#       both. With fewer than 3 reports the load is 1. With no planned time in any report the run has no bar.
#
# The cost of a top-level test is the larger of its own time and the sum of its direct subtests: a parent whose subtests call
# t.Parallel reports no time of its own. All sums run in whole hundredths of a second, so every machine computes the same shards.
set -eu
export LC_ALL=C

# costs <report>...: "<report> <test> <hundredths of a second>" for each top-level test of each report.
costs() {
	awk '
		function attr(line, key) {
			if (!match(line, " " key "=\"[^\"]*\"")) return ""
			return substr(line, RSTART + length(key) + 3, RLENGTH - length(key) - 4)
		}
		/^[ \t]*<testcase / {
			name = attr($0, "name"); t = int(attr($0, "time") * 100 + 0.5)
			if (name !~ /^(Test|Example|Fuzz)/) next
			n = split(name, p, "/")
			if (n == 1) own[FILENAME " " name] = t
			else if (n == 2) kid[FILENAME " " p[1]] += t
		}
		END { for (x in own) { c = own[x]; if (kid[x] > c) c = kid[x]; print x, c } }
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

cmd_times() {
	list=$1; out=$2; shift 2
	readable "$list" "$@"
	new=$(costs "$@" | awk '{ if (!($2 in c) || $3 > c[$2]) c[$2] = $3 } END { for (x in c) printf "%d.%02d %s\n", int(c[x] / 100), c[x] % 100, x }' | sort -k2,2)
	missing=$({ printf '%s\n' "$new"; echo "--"; cat "$list"; } | awk '/^--$/ { inlist = 1; next } !inlist { have[$2] = 1; next } !($1 in have) { print $1 }')
	if [ -n "$missing" ]; then
		echo "flow-shards: the reports hold no time for these listed tests, so $out stays as it is. Run make test to the end first:" >&2
		echo "$missing" | head -5 | sed 's/^/  /' >&2
		exit 1
	fi
	printf '%s\n' "$new" > "$out"
}

cmd_check() {
	times=$1; margin=$2; slow=$3; shift 3
	[ -f "$times" ] || times=/dev/null
	readable "$@"
	costs "$@" | sort | awk -v margin="$margin" -v slow="$slow" -v times="$times" '
		BEGIN { while ((getline l < times) > 0) { split(l, f, " "); known[f[2]] = 1; rec[f[2]] = int(f[1] * 100 + 0.5) } }
		{
			sum[$1] += $3
			if ($2 in known) plan[$1] += rec[$2]
			else if ($3 >= slow * 100) unrecorded[++nu] = sprintf("  %s (%.0f s)", $2, $3 / 100)
		}
		END {
			# The load of the run: the median over the reports of measured time over planned time, in thousandths, never below 1000.
			# A report with no planned time is left out, and fewer than 3 reports give no load.
			# The bar of every report is the mean planned time of the run, plus the margin, in quiet seconds.
			for (r in sum) if (plan[r] > 0) { ratio[++n] = int(sum[r] * 1000 / plan[r] + 0.5); planned += plan[r] }
			for (i = 2; i <= n; i++) for (j = i; j > 1 && ratio[j - 1] > ratio[j]; j--) { v = ratio[j]; ratio[j] = ratio[j - 1]; ratio[j - 1] = v }
			load = (n >= 3) ? ratio[int((n + 1) / 2)] : 1000
			if (load < 1000) load = 1000
			if (nu > 0) {
				printf "make test: these flow tests ran %d s or more and have no recorded time, so the split planned each at the mean time:\n", slow
				for (i = 1; i <= nu; i++) print unrecorded[i]
				print "Run make test-times and commit the times file."
				bad = 1
			}
			# With no planned time in any report n and planned are 0, so no shard is over the bar.
			for (r in sum) if (sum[r] * 100000 * n > planned * (100 + margin) * load) {
				bar = planned * (100 + margin) / (n * 10000); mean = planned / (n * 100)
				if (load > 1000) printf "make test: the tests of %s took %.0f s (%.0f s at the load of this run, x%.2f), more than the bar of %.0f s, which is %d percent over the planned %.0f s. The recorded times no longer match the tests.\n", r, sum[r] / 100, sum[r] * 10 / load, load / 1000, bar, margin, mean
				else printf "make test: the tests of %s took %.0f s, more than the bar of %.0f s, which is %d percent over the planned %.0f s. The recorded times no longer match the tests.\n", r, sum[r] / 100, bar, margin, mean
				print "Run make test-times and commit the times file."
				bad = 1
			}
			exit bad
		}' >&2
}

usage() {
	echo "usage: flow-shards.sh assign <list> <times> <count> | times <list> <times> <report>... | check <times> <margin> <slow> <report>..." >&2
	exit 2
}

cmd=${1:-}
if [ "$#" -gt 0 ]; then shift; fi
case $cmd in
assign) [ "$#" -eq 3 ] || usage; cmd_assign "$@" ;;
times) [ "$#" -ge 3 ] || usage; cmd_times "$@" ;;
check) [ "$#" -ge 4 ] || usage; cmd_check "$@" ;;
*) usage ;;
esac
