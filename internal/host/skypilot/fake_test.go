package skypilot

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

const (
	clusterName = "lane-host"
	loginFolder = "/home/lane"
)

// scripts are the scripted sky and ssh command lines of a host.
type scripts struct{ sky, ssh *proctest.Scripted }

// placed is the skypilot block of a test, with the keys that the project gives. An empty field means the project leaves the key out.
// diskSizeGB zero and a nil spot mean the project leaves the key out.
type placed struct {
	cloud, region, instanceType, instanceSizes string
	diskSizeGB                                 int
	spot                                       *bool
}

// flag returns the address of a bool, for the spot key of a placement.
func flag(value bool) *bool { return &value }

// block returns the skypilot block of the placement, with an entry for each key that it sets.
func (p placed) block() *model.Block {
	var entries []model.BlockEntry

	if p.diskSizeGB != 0 {
		entries = append(entries, model.WholeEntry(BlockDiskSizeGB, p.diskSizeGB))
	}

	if p.spot != nil {
		entries = append(entries, model.BoolEntry(BlockSpot, *p.spot))
	}

	for key, value := range map[string]string{BlockCloud: p.cloud, BlockRegion: p.region, BlockInstanceType: p.instanceType, BlockInstanceSizes: p.instanceSizes} {
		if value != "" {
			entries = append(entries, model.TextEntry(key, value))
		}
	}

	return model.NewBlock("test", entries)
}

// hostConfig is a valid host with the given placement. A nil placement means the project gives no block and leaves the choice to SkyPilot.
func hostConfig(placement *placed) model.HostConfig {
	cfg := model.HostConfig{Provider: Name, IdleMinutes: 45, MaxRun: 12 * time.Hour}
	if placement != nil {
		cfg.Block = placement.block()
	}

	return cfg
}

func placement() *placed {
	return &placed{cloud: "gcp", region: "us-central1", instanceType: "n2-standard-8"}
}

// newHost returns a host over scripted sky and ssh runners.
func newHost(t *testing.T, cfg model.HostConfig) (*Host, *proctest.Scripted, *proctest.Scripted) {
	t.Helper()

	sky, ssh := &proctest.Scripted{}, &proctest.Scripted{}

	h, err := New(clusterName, cfg, sky, ssh)
	require.NoError(t, err)

	ssh.Plan("flock from util-linux 2.39.3\n", "flock", "--version")

	return h, sky, ssh
}
