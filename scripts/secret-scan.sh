#!/bin/sh
# usage: secret-scan.sh
# A step of the gate for a candidate head. It runs in the clone of the head. It scans the commits that the head adds to the base with gitleaks,
# and it fails when a line that the head adds holds a secret. A key that only the base history holds is not scanned.
# A merge commit is scanned against each of its parents, and a finding counts only when the diff against every parent holds it. A key that only the resolution of a merge adds is in every diff, so it fails the step.
# A line that one parent already holds is in the diff against the other parent only, so a merge of the base into the head does not fail on a finding that the base already holds.
# A second scan of the diff against the first parent tells the parents apart, because a key twice in one base64 or hex token gives gitleaks two matches with the same line and column.
# The version of gitleaks is GITLEAKS_VERSION of the Makefile. `make gitleaks-install` and `make setup` install it. This script holds no version.
# The project lists the step in gate_steps ("secret-scan": {"command": "sh scripts/secret-scan.sh"}), and it lists scripts/ and the files that gitleaks reads
# (.gitleaks.json, .gitleaks.toml, .gitleaksignore) in gate_program, so a head cannot change the scan that judges it.
# The scan passes --text to git, so a .gitattributes file in any folder of the head, or a NUL byte, cannot hide a key from it.
# The scan runs gitleaks with an empty source folder, an empty ignore path and --ignore-gitleaks-allow, so a .gitleaksignore, a .gitleaks.toml or a gitleaks:allow comment of the head cannot allow a key.
# The step prints its own lines (rule, file, line, commit). It never prints a matched line or the output of gitleaks for a finding.
#
# Environment:
#   BEEHEST_BASE_SHA   the base commit. Empty for a sync head, a landing gate or a local gate: the step then runs no scanner and exits 0.
#
# Exit code: 0 when no finding is new in the head, or when there is no base commit. 1 for a finding, or when the head shares no history with the base commit.
# Else the code of gitleaks when it fails (127 when it is not installed).

if [ -z "$BEEHEST_BASE_SHA" ]; then
	echo "skip the gate has no base commit, so there is no secret scan"
	exit 0
fi

merge_base=$(git merge-base HEAD "$BEEHEST_BASE_SHA" 2> /dev/null)

if [ -z "$merge_base" ]; then
	echo "error the head shares no history with the base commit $BEEHEST_BASE_SHA, so the scan cannot name the commits that the head adds"
	exit 1
fi

tmp=$(mktemp -d "${TMPDIR:-/var/tmp}/secret-scan.XXXXXX") || exit 1
# The folder holds only the files named here.
trap 'rm -f "$tmp/template.tpl" "$tmp/report.txt" "$tmp/kept.txt" "$tmp/first.txt" "$tmp/gitleaks.log"; rmdir "$tmp/empty" "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
mkdir "$tmp/empty"

# One line for each finding: rule, commit, line number, start column, file. The file comes last, so a tab in it stays in the field.
cat > "$tmp/template.tpl" << 'TPL'
{{ range . }}{{ .RuleID }}{{ "\t" }}{{ .Commit }}{{ "\t" }}{{ .StartLine }}{{ "\t" }}{{ .StartColumn }}{{ "\t" }}{{ .File }}
{{ end }}
TPL

# --text reads every file as text, so no .gitattributes of the head (root or nested, "-diff" or "binary") hides a patch from the scanner.
# --diff-merges=separate gives a merge commit one diff against each of its parents. Plain git log prints no diff for a merge, so a key that only a merge resolution holds would pass.
# --redact=100 keeps the matched text out of the log, a temporary file that a kill signal can leave behind. The report template names no field that holds the match.
# gitleaks reads a .gitleaksignore and a .gitleaks.toml in its source folder, whatever --gitleaks-ignore-path says. So the source is an empty folder, and GIT_DIR names the repository.
# --ignore-gitleaks-allow stops a gitleaks:allow comment of the head from allowing a line.
gitdir=$(git rev-parse --absolute-git-dir) || exit 1

# run_scan <log options> <report path> is the only call of gitleaks, so every scan has the same flags.
run_scan() {
	GIT_DIR=$gitdir gitleaks git --no-banner --gitleaks-ignore-path "$tmp/empty" --ignore-gitleaks-allow --exit-code 0 --redact=100 --report-format template --report-template "$tmp/template.tpl" --report-path "$2" \
		--log-opts="$1" "$tmp/empty" > "$tmp/gitleaks.log" 2>&1
	rc=$?
	if [ "$rc" -ne 0 ]; then
		echo "secret-scan: gitleaks failed with code $rc"
		tail -n 20 "$tmp/gitleaks.log"
		exit "$rc"
	fi
}

run_scan "--diff-merges=separate --text $merge_base..HEAD" "$tmp/report.txt"

found=0
: > "$tmp/kept.txt"
: > "$tmp/first.txt"
# gitleaks writes a report file of one empty line when it finds nothing, so only a line with text is a finding.
if [ -f "$tmp/report.txt" ] && grep -q . "$tmp/report.txt"; then
	merges=$(git rev-list --merges -n 1 "$merge_base..HEAD") || {
		echo "secret-scan: git could not list the merge commits of the range"
		exit 1
	}
	if [ -n "$merges" ]; then
		# The diff of each merge against its first parent alone. gitleaks gives no field that tells the parents apart, so the count below needs it.
		rm -f "$tmp/first.txt"
		run_scan "--merges --diff-merges=first-parent --text $merge_base..HEAD" "$tmp/first.txt"
		# gitleaks writes the report file even when the patch has no finding, so a missing file is a scan that did not run.
		if [ ! -f "$tmp/first.txt" ]; then
			echo "secret-scan: the second scan wrote no report"
			exit 1
		fi
		# The diff against the first parent is one of the diffs of the first scan, so each record of it is also in the first report.
		if [ -n "$(grep -vxF -f "$tmp/report.txt" "$tmp/first.txt")" ]; then
			echo "secret-scan: the two scans disagree"
			exit 1
		fi
	fi

	# A merge commit has one diff for each parent, so gitleaks reports a line once for each parent whose diff adds it. Only a line that every diff adds is new in the merge. A commit with one parent has one diff.
	# Two matches inside one decoded base64 or hex token have the same line and the same column, so a repeat in the report does not tell a match from a parent.
	# So the step counts parents: with N parents it keeps a record when the first diff holds it and the other N-1 diffs hold it at least N-1 times.
	# The column is then dropped, so a line with two matches is one finding.
	sort -u "$tmp/report.txt" | while IFS= read -r record; do
		[ -n "$record" ] || continue
		commit=$(printf '%s\n' "$record" | cut -f2)
		set -- $(git rev-list --parents -n 1 "$commit" 2> /dev/null)
		parents=$(($# - 1))
		total=$(grep -cxF -e "$record" "$tmp/report.txt")
		first=$(grep -cxF -e "$record" "$tmp/first.txt")
		if [ "$parents" -lt 2 ] || { [ "$first" -ge 1 ] && [ $((total - first)) -ge $((parents - 1)) ]; }; then
			printf '%s\n' "$record" | cut -f1-3,5-
		fi
	done | sort -u > "$tmp/kept.txt"

	tab=$(printf '\t')
	while IFS=$tab read -r rule commit line file; do
		echo "secret-scan: refused $file:$line rule $rule in commit $(printf '%s' "$commit" | cut -c1-12)"
		found=$((found + 1))
	done < "$tmp/kept.txt"
fi

echo "secret-scan: $found finding(s)"
[ "$found" -eq 0 ]
