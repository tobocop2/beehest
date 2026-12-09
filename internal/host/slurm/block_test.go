package slurm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
)

// every returns a block that gives each key that the schema declares, so a key that the decode forgets shows as a missing value.
func every(t *testing.T) *model.Block {
	t.Helper()

	var entries []model.BlockEntry

	fixed := map[string]string{BlockMemory: "16G", BlockScratch: "16G", BlockKnownHosts: model.KnownHostsAcceptNew, BlockControlPersist: "90s"}

	for _, arg := range Block().Args {
		switch {
		case arg.Key == BlockCPUs:
			entries = append(entries, model.WholeEntry(arg.Key, 8))
		case fixed[arg.Key] != "":
			entries = append(entries, model.TextEntry(arg.Key, fixed[arg.Key]))
		case arg.Kind == config.WholeArg:
			entries = append(entries, model.WholeEntry(arg.Key, 2222))
		case arg.Key == BlockIdentity || arg.Key == BlockWorkRoot:
			entries = append(entries, model.TextEntry(arg.Key, "/home/ci/"+arg.Key))
		default:
			entries = append(entries, model.TextEntry(arg.Key, arg.Key+"-value"))
		}
	}

	return model.NewBlock("p.star:3:4", entries)
}

func TestBlock_DeclaresTheKeysOfTheLinkAndOnlyOptionalOnes(t *testing.T) {
	t.Parallel()

	declared := Block()

	assert.Equal(t, "slurm", declared.Name)

	keys := make([]string, 0, len(declared.Args))
	for _, arg := range declared.Args {
		keys = append(keys, arg.Key)

		assert.True(t, arg.Optional, arg.Key)
	}

	assert.ElementsMatch(t, []string{"address", "user", "port", "identity", "work_root", "known_hosts", "cpus", "memory", "scratch", "control_persist"}, keys)
}

func TestDecodeBlock_ReadsEveryKeyTheBlockDeclares(t *testing.T) {
	t.Parallel()

	got, err := decodeBlock(every(t))

	require.NoError(t, err)
	assert.Equal(t, block{
		at: "p.star:3:4", address: "address-value", user: "user-value", port: 2222, identity: "/home/ci/identity",
		workRoot: "/home/ci/work_root", knownHosts: model.KnownHostsAcceptNew,
		resources: Resources{CPUs: 8, Memory: "16G", Scratch: "16G"}, controlPersist: 90 * time.Second,
	}, got)
}

func TestDecodeBlock_ANilBlockAndAnEmptyBlockGiveEveryKeyEmptyAndTheDefaultControlPersist(t *testing.T) {
	t.Parallel()

	for name, from := range map[string]*model.Block{"nil": nil, "empty": model.NewBlock("p.star:1:1", nil)} {
		got, err := decodeBlock(from)

		require.NoError(t, err, name)
		assert.Equal(t, block{at: from.At(), controlPersist: link.DefaultControlPersist}, got, name)
		assert.Equal(t, time.Minute, got.controlPersist, name)
	}
}

func TestDecodeBlock_ControlPersistZeroTurnsTheSharingOffAndAWholeSecondValueIsKept(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]time.Duration{"0": 0, "1s": time.Second, "10m": 10 * time.Minute} {
		got, err := decodeBlock(model.NewBlock("t", []model.BlockEntry{model.TextEntry(BlockControlPersist, text)}))

		require.NoError(t, err, text)
		assert.Equal(t, want, got.controlPersist, text)
	}
}

func TestDecodeBlock_ControlPersistRefusesWhatSshCouldNotReadAndNamesTheKey(t *testing.T) {
	t.Parallel()

	for _, text := range []string{"-5s", "soon", "", "500ms", "1.5s"} {
		_, err := decodeBlock(model.NewBlock("p.star:3:4", []model.BlockEntry{model.TextEntry(BlockControlPersist, text)}))

		require.ErrorIs(t, err, link.ErrConfig, text)
		assert.Contains(t, err.Error(), "`host.slurm.control_persist` must be a whole number of seconds", text)
		assert.Contains(t, err.Error(), "p.star:3:4", text)
	}
}

func TestDecodeBlock_RefusesAValueThatTheLinkCouldReadWrongAndNamesTheKeyAndThePosition(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		entry model.BlockEntry
		words string
	}{
		"known hosts empty":     {model.TextEntry(BlockKnownHosts, ""), "`host.slurm.known_hosts` must be strict or accept-new"},
		"port zero":             {model.WholeEntry(BlockPort, 0), "`host.slurm.port` must be from 1 to 65535; got 0"},
		"port negative":         {model.WholeEntry(BlockPort, -1), "got -1"},
		"port over the maximum": {model.WholeEntry(BlockPort, 65536), "got 65536"},
		"cpus zero":             {model.WholeEntry(BlockCPUs, 0), "`host.slurm.cpus` must be from 1 to 4096; got 0"},
		"cpus over the maximum": {model.WholeEntry(BlockCPUs, 4097), "got 4097"},
		"memory empty":          {model.TextEntry(BlockMemory, ""), "`host.slurm.memory` must be a whole number above zero"},
		"memory without number": {model.TextEntry(BlockMemory, "G"), "got `G`"},
		"memory zero":           {model.TextEntry(BlockMemory, "0G"), "got `0G`"},
		"memory two units":      {model.TextEntry(BlockMemory, "4GG"), "got `4GG`"},
		"memory unit inside":    {model.TextEntry(BlockMemory, "4G2"), "got `4G2`"},
		"memory a flag":         {model.TextEntry(BlockMemory, "--wrap=x"), "got `--wrap=x`"},
		"scratch lower case":    {model.TextEntry(BlockScratch, "10g"), "`host.slurm.scratch` must be a whole number above zero"},
		"identity relative":     {model.TextEntry(BlockIdentity, "key"), "`host.slurm.identity` must be an absolute path or start with ~/; got `key`"},
		"identity with control": {model.TextEntry(BlockIdentity, "/a\nb"), "`host.slurm.identity` must hold no control character"},
	} {
		_, err := decodeBlock(model.NewBlock("p.star:3:4", []model.BlockEntry{tc.entry}))

		require.ErrorIs(t, err, link.ErrConfig, name)
		assert.Contains(t, err.Error(), tc.words, name)
		assert.Contains(t, err.Error(), "p.star:3:4", name)
	}
}

func TestDecodeBlock_TheEdgesOfThePortAndTheHomeRelativeIdentity(t *testing.T) {
	t.Parallel()

	for _, port := range []int{1, 65535} {
		got, err := decodeBlock(model.NewBlock("t", []model.BlockEntry{model.WholeEntry(BlockPort, port)}))

		require.NoError(t, err)
		assert.Equal(t, port, got.port)
	}

	got, err := decodeBlock(model.NewBlock("t", []model.BlockEntry{model.TextEntry(BlockIdentity, "~/.ssh/ci")}))

	require.NoError(t, err)
	assert.Equal(t, "~/.ssh/ci", got.identity)
}

func TestDecodeBlock_TheSizeKeysTakeAWholeNumberWithOrWithoutAUnit(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"1", "10", "512M", "16G", "2T", "100K"} {
		got, err := decodeBlock(model.NewBlock("p.star:3:4", []model.BlockEntry{model.TextEntry(BlockMemory, value), model.TextEntry(BlockScratch, value), model.WholeEntry(BlockCPUs, 4096)}))

		require.NoError(t, err, value)
		assert.Equal(t, Resources{CPUs: 4096, Memory: value, Scratch: value}, got.resources, value)
	}
}
