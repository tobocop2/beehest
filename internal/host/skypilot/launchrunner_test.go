package skypilot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStart_OnlySkyLaunchRunsOnTheCommandLineOfTheLaunch(t *testing.T) {
	t.Parallel()

	calls := &cloud{launch: launchWorks}
	launches := &cloud{launch: launchFails}

	require.Error(t, cloudHost(t, calls, WithLaunchRunner(launches)).Up(t.Context()))
	assert.Equal(t, []string{"launch"}, launches.calls)
	assert.Equal(t, []string{"status", "status", "down", "status"}, calls.calls)
}
