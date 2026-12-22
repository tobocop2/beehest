#!/bin/sh
# The units of the parts of the cmd/beehest tests. "flow-shards.sh assign <units> /dev/null <count>" gives each unit to one part, and
# the Makefile calls this script for the rest.
#
#   cmd-shards.sh units <list> <dir>
#       Print the units: each test of <list> but TestScripts, and "TestScripts/<name>" for each script <name> of the folder <dir>.
#   cmd-shards.sh pattern <assignment> <part>
#       Print the -run pattern of the units that <assignment> gives to <part>.
#   cmd-shards.sh check <assignment> <part> <report>
#       Fail when the JUnit report of the run of <part> does not hold each unit of <part>, or holds a test or a script of no unit of <part>.
#   cmd-shards.sh share <report> <part> <timeout>
#       Print the time of the package in the report and its share of <timeout>, a go test duration such as 18m. Above two thirds of
#       <timeout>, print a warning too. It never fails on the time.
set -eu
export LC_ALL=C

readable() {
	for f in "$@"; do
		[ -r "$f" ] || { echo "cmd-shards: cannot read $f" >&2; exit 1; }
	done
}

# part_units <assignment> <part>: the units of <part>, sorted. A part with no unit is an error.
part_units() {
	readable "$1"
	units=$(awk -v p="$2" '$2 == p { print $1 }' "$1" | sort)
	[ -n "$units" ] || { echo "cmd-shards: $1 gives no test to part $2" >&2; exit 1; }
	printf '%s\n' "$units"
}

cmd_units() {
	list=$1; dir=$2
	readable "$list"
	found=0
	for f in "$dir"/*.txt "$dir"/*.txtar; do
		[ -f "$f" ] || continue
		found=1
		f=${f##*/}
		printf 'TestScripts/%s\n' "${f%.*}"
	done
	[ "$found" = 1 ] || { echo "cmd-shards: $dir holds no script" >&2; exit 1; }
	awk '$1 != "TestScripts"' "$list"
}

cmd_pattern() {
	units=$(part_units "$1" "$2")
	# -run splits a pattern at each "|" outside brackets, and each part of it at "/" into one pattern for each level of subtests.
	printf '%s\n' "$units" | awk '
		sub(/^TestScripts\//, "") { scripts = scripts (scripts == "" ? "" : "|") $0; next }
		{ tests = tests (tests == "" ? "" : "|") $0 }
		END {
			if (tests != "") out = "^(" tests ")$"
			if (scripts != "") out = out (out == "" ? "" : "|") "^TestScripts$/^(" scripts ")$"
			print out
		}
	'
}

cmd_check() {
	want=$(part_units "$1" "$2")
	readable "$3"
	got=$(awk '
		/^[ \t]*<testcase / && match($0, / name="[^"]*"/) {
			name = substr($0, RSTART + 7, RLENGTH - 8)
			n = split(name, p, "/")
			if ((n == 1 && name != "TestScripts") || (n == 2 && p[1] == "TestScripts")) print name
		}
	' "$3" | sort)
	differ=$({ printf '%s\n' "$want"; echo "--"; printf '%s\n' "$got"; } | awk '
		/^--$/ { ran = 1; next }
		!ran { want[$1] = 1; next }
		NF { if (!($1 in want)) print "  ran, but is no test of the part: " $1; else if ($1 in got) print "  ran two times: " $1; got[$1] = 1 }
		END { for (u in want) if (!(u in got)) print "  did not run: " u }
	')
	[ -z "$differ" ] || { echo "cmd-shards: the run of part $2 and its assignment differ:" >&2; echo "$differ" >&2; exit 1; }
}

cmd_share() {
	readable "$1"
	awk -v part="$2" -v limit="$3" '
		/^[ \t]*<testsuite / && match($0, / time="[0-9.]+"/) { seconds += substr($0, RSTART + 7, RLENGTH - 8) }
		END {
			rest = limit
			while (match(rest, /^[0-9]+[hms]/)) {
				n = substr(rest, 1, RLENGTH - 1); u = substr(rest, RLENGTH, 1)
				all += n * (u == "h" ? 3600 : u == "m" ? 60 : 1)
				rest = substr(rest, RLENGTH + 1)
			}
			if (all == 0 || rest != "") { print "cmd-shards: cannot read the duration " limit; exit 0 }
			printf "cmd-shards: part %s ran %d s, %d%% of the %s limit\n", part, seconds, seconds * 100 / all, limit
			if (seconds * 3 > all * 2) printf "::warning::cmd-shards: part %s is above two thirds of the %s limit. Raise CMD_SHARD_COUNT and the matrix in ci.yaml.\n", part, limit
		}
	' "$1"
}

usage() {
	echo "usage: cmd-shards.sh units <list> <dir> | pattern <assignment> <part> | check <assignment> <part> <report> | share <report> <part> <timeout>" >&2
	exit 2
}

cmd=${1:-}
if [ "$#" -gt 0 ]; then shift; fi
case $cmd in
units) [ "$#" -eq 2 ] || usage; cmd_units "$@" ;;
pattern) [ "$#" -eq 2 ] || usage; cmd_pattern "$@" ;;
check) [ "$#" -eq 3 ] || usage; cmd_check "$@" ;;
share) [ "$#" -eq 3 ] || usage; cmd_share "$@" ;;
*) usage ;;
esac
