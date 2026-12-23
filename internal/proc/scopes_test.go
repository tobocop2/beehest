package proc_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/proc"
)

func TestScopesStart_OneProbeAnswersEveryCallAndAFailedOneWarnsOnceWithItsCause(t *testing.T) {
	t.Parallel()

	noBus := errors.New("no user bus")

	for name, tc := range map[string]struct {
		enabled          bool
		err              error
		want             bool
		probed, warnings int
	}{
		"a scope starts":     {enabled: true, want: true, probed: 1},
		"no scope starts":    {enabled: true, err: noBus, probed: 1, warnings: 1},
		"the setting is off": {err: noBus},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var logged strings.Builder

			probed := 0
			probe := func() error {
				probed++

				return tc.err
			}
			scoped := proc.ScopesStart(tc.enabled, probe, func() *slog.Logger { return slog.New(slog.NewTextHandler(&logged, nil)) })

			assert.Zero(t, probed, "nothing is probed before a step asks")

			for range 3 {
				assert.Equal(t, tc.want, scoped())
			}

			assert.Equal(t, tc.probed, probed)
			assert.Equal(t, tc.warnings, strings.Count(logged.String(), "agents.reap_leftovers"))
			assert.Equal(t, tc.warnings, strings.Count(logged.String(), noBus.Error()), "the warning holds the cause")
		})
	}
}
