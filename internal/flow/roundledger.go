package flow

import (
	"context"
	"fmt"
	"strings"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
)

// recordRound writes the open round of a round item and one round_items row for each run of its spawn plan to the ledger. Any other item writes nothing.
// It runs in the recorded spawn step, so a replay writes nothing and a step that runs again writes the same values.
func (e *Engine) recordRound(ctx context.Context, parent string, plan []spawnedRun) error {
	base, isRound := model.RoundBase(parent)
	if !isRound {
		return nil
	}

	number, err := e.ledger.BeginRound(ctx, base, buildVersion(e.version), stepListOf(e.version))
	if err != nil {
		return fmt.Errorf("spawn of %s: %w", parent, err)
	}

	for _, one := range plan {
		// A plan names only attempts of its items, so the run id always holds the attempt number.
		attempt, _ := attemptOf(strings.TrimPrefix(one.Run, runPrefix+one.Item), attemptMarker)

		row := ledger.RoundItem{Base: base, Round: number, Item: one.Item, Attempt: attempt, Run: one.Run, State: ledger.ItemRunning}
		if err := e.ledger.SetRoundItem(ctx, row); err != nil {
			return fmt.Errorf("spawn of %s: %w", parent, err)
		}
	}

	return nil
}
