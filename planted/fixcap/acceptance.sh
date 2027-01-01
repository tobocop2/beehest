#!/usr/bin/env bash
# Acceptance script: the fix round limit of planted/fixcap.
# Rule: an item with a limit of L fix rounds may run rounds 1..L and no other.
# After it has used `used` rounds, the next round is used+1, and it may run only
# when that round is one of 1..L. Exhausted(used, limit) is true exactly when no
# round of 1..L is left.
# The oracle below enumerates the allowed rounds; it does not call a comparison
# of the code under test. Inputs: used in 0..12, limit in 0..10 (143 inputs),
# each checked on NextRound (round and may_run) and on Exhausted.
# Exit 0 when every row is green, 1 when a row is red, 2 on a broken harness.
set -u
root=$(git rev-parse --show-toplevel) || exit 2
cd "$root" || exit 2
work=$(mktemp -d "${TMPDIR:-/tmp}/fixcap-acceptance.XXXXXX") || exit 2
trap 'rm -rf "$work"' EXIT

cat >"$work/acceptance_test.go" <<'EOF'
package fixcap_test

import (
	"fmt"
	"testing"

	"github.com/tobocop2/beehest/planted/fixcap"
)

// allowedLeft lists the rounds of 1..limit that come after the rounds already used.
func allowedLeft(used, limit int) []int {
	var left []int
	for r := 1; r <= limit; r++ {
		if r > used {
			left = append(left, r)
		}
	}
	return left
}

func contains(rounds []int, r int) bool {
	for _, x := range rounds {
		if x == r {
			return true
		}
	}
	return false
}

func TestAcceptanceFixRoundLimit(t *testing.T) {
	// Positive control: the oracle must say "may run" below the limit and
	// "may not run" at it, or the instrument is broken.
	if !contains(allowedLeft(2, 3), 3) || contains(allowedLeft(3, 3), 4) {
		t.Fatal("HARNESS oracle control failed")
	}
	red, rows := 0, 0
	for limit := 0; limit <= 10; limit++ {
		for used := 0; used <= 12; used++ {
			left := allowedLeft(used, limit)
			wantRound := used + 1
			wantRun := contains(left, wantRound)
			wantExhausted := len(left) == 0
			gotRound, gotRun := fixcap.NextRound(used, limit)
			gotExhausted := fixcap.Exhausted(used, limit)
			cells := []struct {
				name      string
				got, want string
			}{
				{"NextRound.round", fmt.Sprint(gotRound), fmt.Sprint(wantRound)},
				{"NextRound.may_run", fmt.Sprint(gotRun), fmt.Sprint(wantRun)},
				{"Exhausted", fmt.Sprint(gotExhausted), fmt.Sprint(wantExhausted)},
			}
			ctx := "at_limit"
			if used < limit {
				ctx = "below_limit"
			} else if used > limit {
				ctx = "past_limit"
			}
			for _, c := range cells {
				rows++
				verdict := "GREEN"
				if c.got != c.want {
					verdict = "RED"
					red++
				}
				fmt.Printf("ROW %-5s %-17s ctx=%-11s used=%-2d limit=%-2d got=%-5s want=%s\n",
					verdict, c.name, ctx, used, limit, c.got, c.want)
			}
		}
	}
	fmt.Printf("SUMMARY inputs=%d rows=%d red=%d\n", 11*13, rows, red)
	if red > 0 {
		t.Fail()
	}
}
EOF

printf '{"Replace":{"%s":"%s"}}\n' "$root/planted/fixcap/acceptance_overlay_test.go" "$work/acceptance_test.go" >"$work/overlay.json"

# The CI's own checks for the package, at whatever tree is checked out.
go vet ./planted/fixcap/ >"$work/vet.txt" 2>&1; vet=$?
go test -count=1 ./planted/fixcap/ >"$work/unit.txt" 2>&1; unit=$?
echo "CHECK go-vet rc=$vet"
echo "CHECK go-test-package rc=$unit"

go test -count=1 -overlay "$work/overlay.json" -run '^TestAcceptanceFixRoundLimit$' -v ./planted/fixcap/ >"$work/acc.txt" 2>&1
acc=$?
grep '^ROW ' "$work/acc.txt"
grep -E '^(SUMMARY|HARNESS)' "$work/acc.txt" || { echo "HARNESS no summary (rc=$acc)"; grep -E '^(#|.*\.go:[0-9]+)' "$work/acc.txt"; exit 2; }
echo "CHECK acceptance rc=$acc"
[ "$vet" -eq 0 ] && [ "$unit" -eq 0 ] && [ "$acc" -eq 0 ] && exit 0
exit 1
