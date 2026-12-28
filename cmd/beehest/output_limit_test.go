package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestSkyRunners_ALaunchKeepsTheEndOfALongLogAndFailsNoCallForIt(t *testing.T) {
	t.Parallel()

	sky, launch := skyRunners(model.HostConfig{SetupCommand: "make deps", MaxRun: time.Hour}, time.Minute)

	assert.Equal(t, model.OutputLimit, launch.KeepEnd)
	assert.Equal(t, time.Hour+time.Minute, launch.Timeout)
	assert.Zero(t, sky.KeepEnd, "a sky call that beehest reads is whole, or it fails")
	assert.Equal(t, time.Minute, sky.Timeout)
}
