package skypilot

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
)

// cloud is a sky command line over one cluster. status lists it, launch makes it and down deletes it.
type cloud struct {
	listed bool
	// others are the clusters of other names, which only a read of all clusters lists.
	others []string
	// first holds the words of the first call.
	first []string
	// status, when set, answers every `sky status` call in place of the listing.
	status *model.CommandResult
	// launch runs at each `sky launch`, after the machine is made, and gives its result.
	launch func() model.CommandResult
	// keeps makes `sky down` fail and leave the cluster.
	keeps bool
	// afterDown, when set, answers every `sky status` call after a `sky down`.
	afterDown *model.CommandResult
	calls     []string
	// downErr is the state of the context of the `sky down` call.
	downErr error
}

func (c *cloud) Run(ctx context.Context, args []string) model.CommandResult {
	c.calls = append(c.calls, args[0])
	if c.first == nil {
		c.first = args
	}

	switch args[0] {
	case "status":
		return c.list(ctx, args)
	case "launch":
		c.listed = true

		return c.launch()
	case "down":
		c.downErr = ctx.Err()
		if c.afterDown != nil {
			c.status = c.afterDown
		}

		if c.keeps {
			return model.CommandResult{ExitCode: 1, Stderr: "no such luck"}
		}

		c.listed = false

		return model.CommandResult{}
	}

	return model.CommandResult{ExitCode: 99}
}

// list answers `sky status`.
func (c *cloud) list(ctx context.Context, args []string) model.CommandResult {
	// As the runner of a real command: a call on a canceled context gives no list.
	if err := ctx.Err(); err != nil {
		return model.CommandResult{ExitCode: 1, Stderr: err.Error()}
	}

	if c.status != nil {
		return *c.status
	}

	var rows []string
	if c.listed {
		rows = append(rows, `{"name": "lane-host", "status": "INIT"}`)
	}

	if args[len(args)-1] == "-u" {
		for _, other := range c.others {
			rows = append(rows, `{"name": "`+other+`", "status": "UP"}`)
		}
	}

	return model.CommandResult{Stdout: "[" + strings.Join(rows, ", ") + "]"}
}

func (c *cloud) deleted() bool { return slices.Contains(c.calls, "down") }

func launchFails() model.CommandResult {
	return model.CommandResult{ExitCode: 1, Stderr: "boom"}
}

func launchWorks() model.CommandResult { return model.CommandResult{} }

// cloudHost is a host over a cloud, with an ssh that has flock.
func cloudHost(t *testing.T, sky *cloud, options ...Option) *Host {
	t.Helper()

	_, scripted, ssh := newHost(t, hostConfig(nil))
	require.Empty(t, scripted.Calls)

	h, err := New(clusterName, hostConfig(nil), sky, ssh, options...)
	require.NoError(t, err)

	return h
}

func TestStart_AFailedStartOfAClusterThatDidNotExistDeletesIt(t *testing.T) {
	t.Parallel()

	sky := &cloud{launch: launchFails}

	err := cloudHost(t, sky).Up(t.Context())

	require.ErrorIs(t, err, link.ErrCommand)
	require.ErrorContains(t, err, "boom")
	require.NotErrorIs(t, err, host.ErrLeftBehind)
	assert.Equal(t, []string{"status", "launch", "status", "down", "status"}, sky.calls)
	assert.False(t, sky.listed)
}

func TestStart_AClusterThatThisStartDidNotCreateIsNeverDeleted(t *testing.T) {
	t.Parallel()

	unread := model.CommandResult{ExitCode: 1, Stderr: "the server does not answer"}
	garbage := model.CommandResult{Stdout: "no list here"}

	for name, tc := range map[string]struct {
		sky   *cloud
		fails bool
	}{
		"the cluster existed":                  {&cloud{listed: true, launch: launchFails}, true},
		"another user has this name":           {&cloud{others: []string{clusterName}, launch: launchFails}, true},
		"the read before the start fails":      {&cloud{status: &unread, launch: launchFails}, true},
		"the read before the start is unknown": {&cloud{status: &garbage, launch: launchFails}, true},
		"the start works":                      {&cloud{launch: launchWorks}, false},
	} {
		err := cloudHost(t, tc.sky).Up(t.Context())

		assert.Equal(t, tc.fails, err != nil, "%s: %v", name, err)
		assert.False(t, tc.sky.deleted(), "%s: %v", name, tc.sky.calls)
	}
}

func TestStart_AFailedStartAfterAListThatWasNotReadDeletesNothingAndSaysThatAHostCanBeLeft(t *testing.T) {
	t.Parallel()

	// SkyPilot writes a note on another cluster before a list of more than one line.
	noted := model.CommandResult{Stdout: "Autodowned cluster: old-host\n[\n  {\n    \"name\": \"other\",\n    \"status\": \"UP\"\n  }\n]\n"}
	sky := &cloud{status: &noted, launch: launchFails}

	err := cloudHost(t, sky).Up(t.Context())

	require.ErrorIs(t, err, link.ErrCommand)
	require.ErrorContains(t, err, "boom")
	require.ErrorContains(t, err, "was not read before the start")
	require.ErrorContains(t, err, "a host can be left")
	assert.Equal(t, []string{"status", "launch"}, sky.calls)
}

func TestStart_AStartThatFailsBeforeSkyLaunchDeletesNothing(t *testing.T) {
	t.Parallel()

	sky := &cloud{launch: launchWorks}
	cfg := hostConfig(nil)
	cfg.SetupCommand = "make setup"
	h, err := New(clusterName, cfg, sky, nil, WithCheckout("beehest", "main", "https://example.test/o/n.git"))
	require.NoError(t, err)

	h.write = func(string, []byte, os.FileMode) error { return errors.New("disk full") }

	require.ErrorContains(t, h.Up(t.Context()), "disk full")
	assert.Empty(t, sky.calls)
}

func TestStart_AHostThatIsNewAndHasNoFlockIsDeletedAndOneThatExistedIsNot(t *testing.T) {
	t.Parallel()

	for name, existed := range map[string]bool{"new": false, "existed": true} {
		sky := &cloud{listed: existed, launch: launchWorks}
		h, _, ssh := newHost(t, hostConfig(nil))
		h.sky = sky
		ssh.PlanFail("flock: not found", "flock", "--version")

		require.Error(t, h.Up(t.Context()), name)
		assert.Equal(t, !existed, sky.deleted(), "%s: %v", name, sky.calls)
	}
}

func TestStart_ACancelledRunStillDeletesTheClusterAndSaysWhatIsLeft(t *testing.T) {
	t.Parallel()

	for name, keeps := range map[string]bool{"deleted": false, "left": true} {
		ctx, cancel := context.WithCancel(t.Context())
		sky := &cloud{keeps: keeps, launch: func() model.CommandResult {
			cancel()

			return launchFails()
		}}

		err := cloudHost(t, sky).Up(ctx)

		require.ErrorIs(t, err, link.ErrCommand, name)
		require.True(t, sky.deleted(), "%s: %v", name, sky.calls)
		require.NoError(t, sky.downErr, name+": the delete runs on a context that the cancel does not end")
		assert.Equal(t, keeps, errors.Is(err, host.ErrLeftBehind), "%s: %v", name, err)

		if keeps {
			require.ErrorContains(t, err, "lane-host")
			require.ErrorContains(t, err, "no such luck")
		}
	}
}

func TestStart_ACancelledRunWhoseReadAfterTheDeleteFailsSaysThatAHostCanBeLeft(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	sky := &cloud{afterDown: &model.CommandResult{ExitCode: 1, Stderr: "the server is gone"}, launch: func() model.CommandResult {
		cancel()

		return launchFails()
	}}

	err := cloudHost(t, sky).Up(ctx)

	require.True(t, sky.deleted(), "%v", sky.calls)
	require.ErrorIs(t, err, host.ErrLeftBehind)
	assert.ErrorContains(t, err, "the server is gone")
}

func TestStart_AFailedStartDeletesNothingWhenTheSecondReadShowsAClusterWithTheSameNameOnACloudOrFails(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		during   func(*cloud)
		says     string
		canceled bool
	}{
		"another cluster appeared":      {func(c *cloud) { c.others = []string{"Lane.Host"} }, "SkyPilot has cluster Lane.Host,", false},
		"the read fails":                {func(c *cloud) { c.status = &model.CommandResult{ExitCode: 1, Stderr: "the server is gone"} }, "the server is gone", false},
		"the read fails after a cancel": {func(c *cloud) { c.status = &model.CommandResult{ExitCode: 1, Stderr: "the server is gone"} }, "the server is gone", true},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		sky := &cloud{}
		sky.launch = func() model.CommandResult {
			tc.during(sky)

			if tc.canceled {
				cancel()
			}

			return launchFails()
		}

		err := cloudHost(t, sky).Up(ctx)

		require.ErrorContains(t, err, "boom", name)
		require.ErrorContains(t, err, tc.says, name)
		require.ErrorContains(t, err, "nothing is deleted and a host can be left", name)
		assert.False(t, sky.deleted(), "%s: %v", name, sky.calls)
		assert.Equal(t, tc.canceled, errors.Is(err, host.ErrLeftBehind), "%s: %v", name, err)
	}
}

func TestStart_AFailedDeleteIsInTheErrorWithTheFailureOfTheStart(t *testing.T) {
	t.Parallel()

	sky := &cloud{keeps: true, launch: launchFails}

	err := cloudHost(t, sky).Up(t.Context())

	require.ErrorContains(t, err, "boom")
	require.ErrorContains(t, err, "no such luck")
	require.NotErrorIs(t, err, host.ErrLeftBehind, "the caller reads the provider and says what is left")
}
