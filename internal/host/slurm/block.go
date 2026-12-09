package slurm

import (
	"strings"
	"time"
	"unicode"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
)

// The keys of the slurm block.
const (
	BlockAddress    = "address"
	BlockUser       = "user"
	BlockPort       = "port"
	BlockIdentity   = "identity"
	BlockWorkRoot   = "work_root"
	BlockKnownHosts = "known_hosts"
	BlockCPUs       = "cpus"
	BlockMemory     = "memory"
	BlockScratch    = "scratch"
	// BlockControlPersist is how long an idle ssh connection stays open for the next call. "0" opens one connection for each call.
	BlockControlPersist = "control_persist"
)

// maxPort is the largest port number.
const maxPort = 65535

// Block returns the schema of the slurm block: the link to the head node, every key optional. The work_root key is declared so that the constructor refuses it with a reason.
func Block() config.Block {
	return config.Block{Name: "slurm", Args: []config.Arg{
		{Key: BlockAddress, Optional: true},
		{Key: BlockUser, Optional: true},
		{Key: BlockPort, Kind: config.WholeArg, Optional: true},
		{Key: BlockIdentity, Optional: true},
		{Key: BlockWorkRoot, Optional: true},
		{Key: BlockKnownHosts, Optional: true},
		{Key: BlockCPUs, Kind: config.WholeArg, Optional: true},
		{Key: BlockMemory, Optional: true},
		{Key: BlockScratch, Optional: true},
		{Key: BlockControlPersist, Optional: true},
	}}
}

// block is the slurm block of the cluster, as the project file wrote it: the link to the head node. A key that the file leaves out stays empty.
// The link reads an empty port as the default port and an empty known_hosts as strict.
type block struct {
	at         string // the position of the block in the project file, for a refusal
	address    string
	user       string
	port       int
	identity   string
	workRoot   string
	knownHosts string
	resources  Resources
	// controlPersist is the idle time of the shared ssh connection. A block that leaves out control_persist gets the default.
	controlPersist time.Duration
}

// decodeBlock reads the slurm block once. A nil block gives every key empty. The link refuses an address, a user or a known_hosts value that ssh could read as an option.
func decodeBlock(from *model.Block) (block, error) {
	settings := block{at: from.At()}

	settings.address, _ = from.Text(BlockAddress)
	settings.user, _ = from.Text(BlockUser)
	settings.identity, _ = from.Text(BlockIdentity)
	settings.workRoot, _ = from.Text(BlockWorkRoot)

	if err := settings.decodeConnection(from); err != nil {
		return block{}, err
	}

	return settings, checkPath(from.At(), BlockIdentity, settings.identity)
}

// decodeConnection reads known_hosts, port, control_persist and the resources, the keys that need a check of their value.
func (b *block) decodeConnection(from *model.Block) error {
	var err error

	if b.knownHosts, err = decodeKnownHosts(from); err != nil {
		return err
	}

	if b.port, b.resources, err = decodeNumbers(from); err != nil {
		return err
	}

	b.controlPersist, err = link.DecodeControlPersist(from, string(Name))

	return err
}

// decodeNumbers reads the port and the resources, the keys that hold a number.
func decodeNumbers(from *model.Block) (int, Resources, error) {
	port, err := decodePort(from)
	if err != nil {
		return 0, Resources{}, err
	}

	resources, err := decodeResources(from)

	return port, resources, err
}

// decodeKnownHosts reads known_hosts. A block that leaves it out gives empty, which the link reads as strict. A key that is written empty is refused.
func decodeKnownHosts(from *model.Block) (string, error) {
	value, given := from.Text(BlockKnownHosts)
	if given && value == "" {
		return "", link.Refusal(from.At(), "`host.slurm.known_hosts` must be %s or %s. A host key that changed is always refused", model.KnownHostsStrict, model.KnownHostsAcceptNew)
	}

	return value, nil
}

// decodePort reads the port. A block that leaves it out gives zero, which the link reads as the default port.
func decodePort(from *model.Block) (int, error) {
	port, given := from.Whole(BlockPort)
	if given && (port < 1 || port > maxPort) {
		return 0, link.Refusal(from.At(), "`host.slurm.port` must be from 1 to %d; got %d. Fix the value", maxPort, port)
	}

	return port, nil
}

// checkPath checks a path key of the slurm block: empty, or absolute (or under ~/), with no control character.
func checkPath(at, key, value string) error {
	switch {
	case value == "":
		return nil
	case strings.ContainsFunc(value, unicode.IsControl):
		return link.Refusal(at, "`host.slurm.%s` must hold no control character. Fix the value", key)
	case !strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "~/"):
		return link.Refusal(at, "`host.slurm.%s` must be an absolute path or start with ~/; got `%s`. Fix the value", key, value)
	}

	return nil
}

// Resources is what a job asks of the cluster. A zero or empty field asks for nothing, and Slurm uses the default of its partition.
type Resources struct {
	CPUs    int    // cores for the job, `--cpus-per-task`
	Memory  string // memory for the job on its node, `--mem`
	Scratch string // scratch disk on its node, `--tmp`
}

// maxCPUs is the largest core count that a project may ask for.
const maxCPUs = 4096

// decodeResources reads cpus, memory and scratch. A key that is left out asks for nothing. A key that is written and wrong is refused.
func decodeResources(from *model.Block) (Resources, error) {
	var resources Resources

	cpus, given := from.Whole(BlockCPUs)
	if given && (cpus < 1 || cpus > maxCPUs) {
		return Resources{}, link.Refusal(from.At(), "`host.slurm.cpus` must be from 1 to %d; got %d. Fix the value", maxCPUs, cpus)
	}

	resources.CPUs = cpus

	var err error

	if resources.Memory, err = decodeSize(from, BlockMemory); err != nil {
		return Resources{}, err
	}

	resources.Scratch, err = decodeSize(from, BlockScratch)

	return resources, err
}

// decodeSize reads a size key: a whole number and an optional unit K, M, G or T, as `sbatch --mem` and `--tmp` read it. The key may be left out; written empty or wrong, it is refused.
func decodeSize(from *model.Block, key string) (string, error) {
	value, given := from.Text(key)
	if !given {
		return "", nil
	}

	digits := strings.TrimRight(value, "KMGT")
	if len(value)-len(digits) > 1 || digits == "" || digits[0] == '0' || strings.ContainsFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) {
		return "", link.Refusal(from.At(), "`host.slurm.%s` must be a whole number above zero with an optional unit K, M, G or T, such as `16G`; got `%s`. Fix the value", key, value)
	}

	return value, nil
}
