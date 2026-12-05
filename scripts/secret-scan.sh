#!/bin/sh
# usage: secret-scan.sh
# A step of the gate for a candidate head. It runs in the clone of the head. It scans the commits that the head adds to the base with gitleaks,
# and it exits with the code of gitleaks, so a secret in any of those commits fails the step. A key that only the base history holds is not scanned,
# except when the head merges the base into itself: the merge commit is also shown against the base parent (-m), so what the base side brings is scanned.
# The version of gitleaks is GITLEAKS_VERSION of the Makefile. `make gitleaks-install` and `make setup` install it. This script holds no version.
# The project lists the step in gate_steps ("secret-scan": {"command": "sh scripts/secret-scan.sh"}), and it lists scripts/ and the files that gitleaks reads
# (.gitleaks.json, .gitleaks.toml, .gitleaksignore) in gate_program, so a head cannot change the scan that judges it.
# The scan passes --text to git, so a .gitattributes file in any folder of the head cannot hide a key from it.
#
# Environment:
#   BEEHEST_BASE_SHA   the base commit. Empty for a sync head, a landing gate or a local gate: the step then runs no scanner and exits 0.
#
# Exit code: 0 when gitleaks finds nothing, or when there is no base commit. 1 when the head shares no history with the base commit.
# Else the code of gitleaks (127 when it is not installed).

if [ -z "$BEEHEST_BASE_SHA" ]; then
	echo "skip the gate has no base commit, so there is no secret scan"
	exit 0
fi

merge_base=$(git merge-base HEAD "$BEEHEST_BASE_SHA" 2> /dev/null)

if [ -z "$merge_base" ]; then
	echo "error the head shares no history with the base commit $BEEHEST_BASE_SHA, so the scan cannot name the commits that the head adds"
	exit 1
fi

# --text reads every file as text, so no .gitattributes of the head (root or nested, "-diff" or "binary") hides a patch from the scanner.
# -m prints the patch of a merge commit against each parent, so a key that only a merge resolution holds is scanned too.
gitleaks git --no-banner --log-opts="--text -m $merge_base..HEAD" .
