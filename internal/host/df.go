package host

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// ErrDiskText is returned for a df answer that beehest does not read.
var ErrDiskText = errors.New("df gave an answer that beehest does not read")

const (
	bytesPerKiB     = 1024
	diskHeaderWords = "Filesystem 1024-blocks Used Available Capacity Mounted on"
	diskDataWords   = 6
	diskAvailable   = 3
	diskMount       = 5
	// diskLines is the count of lines of the answer of DiskScript: the header and one line for each folder.
	diskLines = 3
)

// DiskScript is the shell script that reads the disk of a host: the file system of the folder in its argument, and that of TMPDIR of the shell.
const DiskScript = `df -P -k "$1" ` + model.TempExpr

// UnitTempExpr is the shell word for the temporary folder of a job that is a unit of the user manager: TMPDIR of the manager, which can differ
// from the one of the shell, or /tmp when the manager has none. On a host with no user manager it is the value of the shell.
// systemctl quotes a value with a space as $'...'. The word keeps the name in no shell variable, and writes a line for a folder that is not there.
const UnitTempExpr = `"$(set -- "$({ systemctl --user show-environment 2>/dev/null || printf 'TMPDIR=%s\n' "$TMPDIR"; } | sed -n '/^TMPDIR=/{
s/^TMPDIR=//
/^\$/{
s/^..//
s/.$//
s/\\\(.\)/\1/g
}
p
}' | grep . || echo /tmp)"; test -d "$1" || echo "beehest: TMPDIR of a job on this host names $1, which is not a folder. Make that folder on the host" >&2; printf %s "$1")"`

// UnitDiskScript is DiskScript for a host whose jobs are units of the user manager.
const UnitDiskScript = `df -P -k "$1" ` + UnitTempExpr

// ParseDisk reads the answer of DiskScript: `df -P -k` of the work folder and then of the temporary folder.
func ParseDisk(out string) (model.DiskReading, error) {
	lines := model.NonEmptyLines(out)
	if len(lines) != diskLines {
		return model.DiskReading{}, fmt.Errorf("%w: %q", ErrDiskText, model.FirstLine(out))
	}

	work, workMount, workErr := parseFolder(lines[0], lines[1])

	temp, tempMount, tempErr := parseFolder(lines[0], lines[2])
	if err := errors.Join(workErr, tempErr); err != nil {
		return model.DiskReading{}, err
	}

	disk := model.DiskReading{FreeBytes: work, Readable: true}
	if tempMount != workMount {
		disk.TempFolder, disk.TempFreeBytes = tempMount, temp
	}

	return disk, nil
}

// parseFolder reads one line of df under its header: the free bytes and the mount point.
func parseFolder(header, line string) (uint64, string, error) {
	free, err := ParseFreeBytes(header + "\n" + line)
	if err != nil {
		return 0, "", err
	}

	return free, strings.Fields(line)[diskMount], nil
}

// ParseFreeBytes reads `df -P -k` for one file system and returns the free space in bytes.
func ParseFreeBytes(out string) (uint64, error) {
	lines := model.NonEmptyLines(out)
	if len(lines) != 2 || strings.Join(strings.Fields(lines[0]), " ") != diskHeaderWords {
		return 0, fmt.Errorf("%w: %q", ErrDiskText, model.FirstLine(out))
	}

	words := strings.Fields(lines[1])
	if len(words) != diskDataWords {
		return 0, fmt.Errorf("%w: %q", ErrDiskText, lines[1])
	}

	kib, err := strconv.ParseUint(words[diskAvailable], 10, 64)
	if err != nil || kib > math.MaxUint64/bytesPerKiB {
		return 0, fmt.Errorf("%w: %q", ErrDiskText, lines[1])
	}

	return kib * bytesPerKiB, nil
}
