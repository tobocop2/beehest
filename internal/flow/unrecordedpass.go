package flow

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/inbox"
	"github.com/tobocop2/beehest/internal/ledger"
)

// errUnrecordedPass is returned when the workflow store holds a pass of a round that the ledger has no row for.
var errUnrecordedPass = errors.New("the ledger has no record of a pass of a round")

// refuseUnrecordedPass refuses a ledger that is not the one of the workflow store: the ledger numbers the passes of a round, and a start of a pass id that the store holds
// joins that run. So a new round beside such a pass would end at it with no error. The engine writes the row of a pass before it starts the pass, so each pass of its own has one.
func refuseUnrecordedPass(ctx context.Context, runs storeView, held *ledger.Ledger, database config.Database) error {
	rows, err := runs.List(dbos.WithFilterWorkflowIDPrefix(passPrefix), dbos.WithFilterName(itemName), dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	if err != nil {
		return fmt.Errorf("list the passes of the rounds: %w", err)
	}

	for _, row := range rows {
		err := recordedPass(ctx, held, row.ID)
		if errors.Is(err, ledger.ErrNoPass) {
			return unrecordedPass(database, row.ID)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// recordedPass returns ledger.ErrNoPass for the run of a pass that the ledger has no row for.
func recordedPass(ctx context.Context, held *ledger.Ledger, id string) error {
	round, number, isPass := passOfRun(id)
	if !isPass {
		return nil
	}

	key := strings.TrimSuffix(strings.TrimPrefix(id, passPrefix), attemptMarker+strconv.Itoa(round)+passMarker+strconv.Itoa(number))
	_, err := held.PassOf(ctx, key, round, number)

	return err
}

// unrecordedPass is the refusal of a pass that the ledger has no row for, with the way on for the database.
func unrecordedPass(database config.Database, id string) error {
	if database.Postgres() {
		return fmt.Errorf("%w: the database at %s holds the run %s. A new round would stop at that run and start no more items. Set BEEHEST_DATABASE_URL to the address of a new, empty database",
			errUnrecordedPass, database.Host(), id)
	}

	return fmt.Errorf("%w: %s holds the run %s. A new round would stop at that run and start no more items. Move %s and %s away",
		errUnrecordedPass, databaseFile, id, databaseFile, inbox.FileName)
}
