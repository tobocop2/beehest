package skypilot

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// namedHost is a host of the cluster name over a cloud, with an ssh that has flock.
func namedHost(t *testing.T, name string, sky *cloud, options ...Option) *Host {
	t.Helper()

	_, _, ssh := newHost(t, hostConfig(nil))

	h, err := New(name, hostConfig(nil), sky, ssh, options...)
	require.NoError(t, err)

	return h
}

func TestStart_AClusterWithTheSameNameOnACloudRefusesTheStartAndNothingIsStartedOrDeleted(t *testing.T) {
	t.Parallel()

	for name, other := range map[string]string{
		"Build-Host": "build-host",
		"build.host": "build-host",
		"build_host": "Build-Host",
		// 35 characters on Google Cloud, less the suffix of the user: SkyPilot cuts the name and adds two characters of its hash.
		"lane-host-for-the-long-project": "lane-host-for-the-long-2t",
		// 28 characters on SCP.
		"Lane_Host.for-the-long-project": "lane-host-for-th-43",
	} {
		sky := &cloud{others: []string{other}, launch: launchFails}

		err := namedHost(t, name, sky).Up(t.Context())

		require.ErrorIs(t, err, ErrConfig, name)
		require.ErrorContains(t, err, "SkyPilot has cluster "+other+",", name)
		require.ErrorContains(t, err, "sky status -r", name)
		assert.Equal(t, []string{"status"}, sky.calls, name)
		assert.Equal(t, []string{"status", "-o", "json", "-u"}, sky.first, name)
	}
}

func TestStart_AClusterWithAnotherNameOnACloudDoesNotStopTheStart(t *testing.T) {
	t.Parallel()

	sky := &cloud{others: []string{"build-host2", "build--host", "lane-host-for-the-long-zz"}, launch: launchWorks}

	require.NoError(t, namedHost(t, "build-host", sky).Up(t.Context()))
	require.NoError(t, namedHost(t, "lane-host-for-the-long-project", sky).Up(t.Context()))
}

func TestStart_TwoNamesThatCanBeOneOnACloudStartOneAtATime(t *testing.T) {
	t.Parallel()

	for first, second := range map[string]string{
		"lane-host":                      "Lane.Host",
		"lane-host-for-the-long-project": "Lane_Host.for-the-long-project",
	} {
		locks := filepath.Join(t.TempDir(), "starts")
		waiting := &cloud{launch: launchWorks}
		other := namedHost(t, second, waiting, WithStartLocks(locks))

		var waited error

		running := &cloud{launch: func() model.CommandResult {
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()

			waited = other.Up(ctx)

			return launchWorks()
		}}

		require.NoError(t, namedHost(t, first, running, WithStartLocks(locks)).Up(t.Context()))
		require.ErrorIs(t, waited, context.DeadlineExceeded, second)
		assert.Empty(t, waiting.calls, second)
	}
}

func TestStart_TwoNamesThatShareOnlyTheirFirstCharactersDoNotWaitForEachOther(t *testing.T) {
	t.Parallel()

	locks := filepath.Join(t.TempDir(), "starts")
	other := namedHost(t, "beehest-builder-2", &cloud{launch: launchWorks}, WithStartLocks(locks))

	var during error

	running := &cloud{launch: func() model.CommandResult {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		during = other.Up(ctx)

		return launchWorks()
	}}

	require.NoError(t, namedHost(t, "beehest-builder-1", running, WithStartLocks(locks)).Up(t.Context()))
	require.NoError(t, during)
}
