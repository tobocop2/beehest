package flow

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openLimit is the longest that the openers of one test have, so that an open that hangs fails by name.
const openLimit = time.Minute

// The serve command and many status commands start on one new database: each makes the tables of the workflow library, and none fails.
func TestOpenClient_ManyCommandsThatOpenOneNewPostgresDatabaseAtOnceAllOpenIt(t *testing.T) {
	t.Parallel()

	const openers = 8

	h := postgresHarness(t)
	ctx, cancel := context.WithTimeout(t.Context(), openLimit)
	t.Cleanup(cancel)

	options := make([]Options, openers)

	for i := range options {
		options[i] = h.opts
		options[i].StateDir = t.TempDir() + "/state"
		options[i].Database = sameDatabase(t, h.opts.Database)
	}

	start, failures := make(chan struct{}), make([]error, openers)

	var opened sync.WaitGroup

	for i := range options {
		opened.Go(func() {
			<-start

			client, err := OpenClient(ctx, options[i], ReleaseDeps{})
			if err == nil {
				err = client.Close()
			}

			failures[i] = err
		})
	}

	close(start)
	opened.Wait()

	for i, err := range failures {
		require.NoError(t, err, "opener %d", i)
	}

	assert.NoError(t, ctx.Err(), "every opener ended in the limit")
}
