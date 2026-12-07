#!/bin/sh
# usage: name-scan.sh <list>
# A step of the gate for a candidate head. It refuses a diff that holds a name of a private list, so the name cannot reach a public branch.
# <list> is a text file of names, one for each line, outside every clone. Blank lines and lines that start with # are skipped. A CR at a line end is removed.
# A name is text, not a pattern. A name of fewer than 4 bytes is refused, because it matches almost every diff.
# The step builds a gitleaks config with one content rule and one path rule for each name, and scans every commit of <merge base>..HEAD, added lines and file paths.
# The config, the ignore folder, --ignore-gitleaks-allow and the git option --text keep a file of the head from changing the scan. The project lists scripts/ in gate_program, so the head cannot change this script.
# A merge commit has one diff for each parent. A second scan of the diff against the first parent tells the parents apart, because gitleaks gives two matches inside one decoded token the same line and column.
# The step prints its own lines from a report template. It never prints a name, a matched line, a rule pattern or the output of gitleaks.
#
# Environment:
#   BEEHEST_BASE_SHA   the base commit. Empty for a sync head or a landing gate: the step then scans nothing and exits 0.
#
# Exit code: 0 clean, or a skip, or a list with no names. 1 a finding, a list inside the work tree, a missing list, a short name, or a head with no shared history with the base.
# 2 no list argument. The code of gitleaks when it fails (127 when it is absent).

list=$1

if [ -z "$list" ]; then
	echo "name-scan: no list argument"
	exit 2
fi

if [ -z "$BEEHEST_BASE_SHA" ]; then
	echo "name-scan: skip the gate has no base commit, so there is no diff to scan"
	exit 0
fi

if [ ! -f "$list" ]; then
	echo "name-scan: the list of names is missing"
	exit 1
fi

if ! command -v gitleaks > /dev/null 2>&1; then
	echo "name-scan: gitleaks is not installed"
	exit 127
fi

top=$(git rev-parse --show-toplevel 2> /dev/null) || {
	echo "name-scan: this is not a git work tree"
	exit 1
}
top=$(cd "$top" && pwd -P)
listdir=$(cd "$(dirname "$list")" && pwd -P)

case "$listdir/" in
"$top"/*)
	echo "name-scan: the list of names lies inside the work tree"
	exit 1
	;;
esac

mb=$(git merge-base HEAD "$BEEHEST_BASE_SHA" 2> /dev/null)
if [ -z "$mb" ]; then
	echo "name-scan: the head shares no history with the base commit"
	exit 1
fi

tmp=$(mktemp -d "${TMPDIR:-/var/tmp}/name-scan.XXXXXX") || exit 1
# The folder holds only the files named here.
trap 'rm -f "$tmp/config.toml" "$tmp/template.tpl" "$tmp/report.txt" "$tmp/pathfiles.txt" "$tmp/kept.txt" "$tmp/first.txt" "$tmp/gitleaks.log"; rmdir "$tmp/empty" "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
mkdir "$tmp/empty"

tab=$(printf '\t')
count=0
lineno=0
: > "$tmp/config.toml"

while IFS= read -r line || [ -n "$line" ]; do
	lineno=$((lineno + 1))
	# The trim also removes the CR of a CRLF line end.
	line=$(printf '%s' "$line" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//')
	case "$line" in
	"" | "#"*) continue ;;
	esac
	# wc -c counts bytes in every shell, so the length does not depend on the shell that runs the step.
	size=$(($(printf '%s' "$line" | wc -c) + 0))
	if [ "$size" -lt 4 ]; then
		echo "name-scan: line $lineno of the list holds a name of fewer than 4 bytes"
		exit 1
	fi
	count=$((count + 1))
	# RE2 metacharacters are escaped, so the name is text. Then the text is escaped for a TOML basic string.
	rx=$(printf '%s' "$line" | sed 's/[][\.*+?(){}|^$]/\\&/g; s/\\/\\\\/g; s/"/\\"/g')
	{
		printf '[[rules]]\nid = "name-%s"\ndescription = "a name of the private list"\nregex = "(?i)%s"\n\n' "$count" "$rx"
		printf '[[rules]]\nid = "path-%s"\ndescription = "a name of the private list, in a file path"\npath = "(?i)%s"\n\n' "$count" "$rx"
	} >> "$tmp/config.toml"
done < "$list"

if [ "$count" -eq 0 ]; then
	echo "name-scan: the list holds no names"
	exit 0
fi

# One line for each finding: kind (C for content, P for path), rule, commit, line number, start column, file. The file comes last, so a tab in it stays in the field.
# The report file is a temporary file. The step prints a path only when no path rule matched it.
cat > "$tmp/template.tpl" << 'TPL'
{{ range . }}{{ if hasPrefix "path-" .RuleID }}P{{ else }}C{{ end }}{{ "\t" }}{{ .RuleID }}{{ "\t" }}{{ .Commit }}{{ "\t" }}{{ .StartLine }}{{ "\t" }}{{ .StartColumn }}{{ "\t" }}{{ .File }}
{{ end }}
TPL

# --text reads the added bytes whatever the head says in .gitattributes (-diff, binary) or holds (a NUL byte).
# --no-renames lists a renamed file as an added file, so the path rules and the content rules see it.
# --diff-merges=separate gives a merge commit one diff against each of its parents. Plain git log prints no diff for a merge, so a name added only by the resolution of a merge would pass.
# --redact=100 changes only the matched text in the gitleaks log and report, which are temporary files. No test sees it. It keeps a name out of /var/tmp if a kill signal stops the step before its cleanup.
# gitleaks reads a .gitleaksignore in its source folder, whatever --gitleaks-ignore-path says. So the source is an empty folder, and GIT_DIR names the repository.
gitdir=$(git rev-parse --absolute-git-dir) || exit 1

# run_scan <log options> <report path> is the only call of gitleaks, so every scan has the same flags.
run_scan() {
	GIT_DIR=$gitdir gitleaks git --no-banner --config "$tmp/config.toml" --gitleaks-ignore-path "$tmp/empty" --ignore-gitleaks-allow --exit-code 0 --redact=100 \
		--report-format template --report-template "$tmp/template.tpl" --report-path "$2" --log-opts="$1" "$tmp/empty" > "$tmp/gitleaks.log" 2>&1
	rc=$?
	if [ "$rc" -ne 0 ]; then
		echo "name-scan: gitleaks failed with code $rc"
		exit "$rc"
	fi
}

run_scan "--diff-merges=separate --text --no-textconv --no-renames $mb..HEAD" "$tmp/report.txt"

found=0
: > "$tmp/kept.txt"
: > "$tmp/pathfiles.txt"
: > "$tmp/first.txt"
# gitleaks writes a report file of one empty line when it finds nothing, so only a line with text is a finding.
if [ -f "$tmp/report.txt" ] && grep -q . "$tmp/report.txt"; then
	merges=$(git rev-list --merges -n 1 "$mb..HEAD") || {
		echo "name-scan: git could not list the merge commits of the range"
		exit 1
	}
	if [ -n "$merges" ]; then
		# The diff of each merge against its first parent alone. gitleaks gives no field that tells the parents apart, so the count below needs it.
		rm -f "$tmp/first.txt"
		run_scan "--merges --diff-merges=first-parent --text --no-textconv --no-renames $mb..HEAD" "$tmp/first.txt"
		# gitleaks writes the report file even when the patch has no finding, so a missing file is a scan that did not run.
		if [ ! -f "$tmp/first.txt" ]; then
			echo "name-scan: the second scan wrote no report"
			exit 1
		fi
		# The diff against the first parent is one of the diffs of the first scan, so each record of it is also in the first report.
		if [ -n "$(grep -vxF -f "$tmp/report.txt" "$tmp/first.txt")" ]; then
			echo "name-scan: the two scans disagree"
			exit 1
		fi
	fi

	# A merge commit has one diff for each parent, so gitleaks reports a line once for each parent whose diff adds it. A line that a parent already holds is in the diff against the other parent only.
	# That line comes from the other side of the merge: the commits of the head scanned it, or the base holds it. Only a line that every diff adds is new in the merge. A commit with one parent has one diff.
	# Two matches inside one decoded base64 or hex token, and the path finding of each hunk of a file, have the same line and the same column, so a repeat in the report does not tell a match from a parent.
	# So the step counts parents: with N parents it keeps a record when the first diff holds it and the other N-1 diffs hold it at least N-1 times.
	# The column is then dropped, so a line with two matches is one finding.
	sort -u "$tmp/report.txt" | while IFS= read -r record; do
		[ -n "$record" ] || continue
		commit=$(printf '%s\n' "$record" | cut -f3)
		set -- $(git rev-list --parents -n 1 "$commit" 2> /dev/null)
		parents=$(($# - 1))
		total=$(grep -cxF -e "$record" "$tmp/report.txt")
		first=$(grep -cxF -e "$record" "$tmp/first.txt")
		if [ "$parents" -lt 2 ] || { [ "$first" -ge 1 ] && [ $((total - first)) -ge $((parents - 1)) ]; }; then
			printf '%s\n' "$record" | cut -f1-4,6-
		fi
	done | sort -u > "$tmp/kept.txt"

	# A file that a path rule matched has a name in its path. gitleaks decides that, so the step has no second matcher.
	while IFS=$tab read -r kind rule commit line file; do
		if [ "$kind" = P ]; then
			printf '%s\n' "$file" >> "$tmp/pathfiles.txt"
		fi
	done < "$tmp/kept.txt"

	while IFS=$tab read -r kind rule commit line file; do
		case "$kind" in
		P)
			echo "name-scan: refused a path in commit $(printf '%s' "$commit" | cut -c1-12) rule $rule (path withheld)"
			;;
		C)
			if grep -qxF -e "$file" "$tmp/pathfiles.txt"; then
				echo "name-scan: refused line $line of a file with a withheld path rule $rule"
			else
				echo "name-scan: refused $file:$line rule $rule"
			fi
			;;
		*) continue ;;
		esac
		found=$((found + 1))
	done < "$tmp/kept.txt"
fi

echo "name-scan: $found finding(s)"
[ "$found" -eq 0 ]
