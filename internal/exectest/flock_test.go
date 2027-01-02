package exectest

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

// verdict records how RequireFlock ended the test that called it.
type verdict struct {
	testing.TB

	failed, skipped bool
}

func (v *verdict) Helper()      {}
func (v *verdict) Fatal(...any) { v.failed = true }
func (v *verdict) Skip(...any)  { v.skipped = true }

func TestFlock_AMachineWithoutItFailsOnLinuxAndSkipsElsewhere(t *testing.T) {
	t.Parallel()

	missing := func(string) (string, error) { return "", errors.New("not found") }
	there := func(string) (string, error) { return "/usr/bin/flock", nil }

	for name, c := range map[string]struct {
		system          string
		look            func(string) (string, error)
		failed, skipped bool
	}{
		"linux without flock": {system: "linux", look: missing, failed: true},
		"macOS without flock": {system: "darwin", look: missing, skipped: true},
		"linux with flock":    {system: "linux", look: there},
		"macOS with flock":    {system: "darwin", look: there},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := &verdict{}
			found, err := flockOn(c.system, c.look)
			requireFlock(got, found, err)

			assert.Equal(t, c.failed, got.failed, "failed")
			assert.Equal(t, c.skipped, got.skipped, "skipped")
		})
	}
}

func TestRequireFlock_AnswersAsFlockDoes(t *testing.T) {
	t.Parallel()

	got := &verdict{}
	RequireFlock(got)

	found, err := Flock()
	assert.Equal(t, err != nil, got.failed)
	assert.Equal(t, err == nil && !found, got.skipped)
}
