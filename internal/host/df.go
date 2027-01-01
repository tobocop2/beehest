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
	// diskLines is the count of lines of each table in the answer of DiskScript: the header and one line for each folder.
	diskLines = 3
	// inodeHeaderWord is the second word of the header of `df -P -i` of GNU and busybox. Another df prints another table, which is not read.
	inodeHeaderWord = "Inodes"
	inodeTotal      = 1
	inodeFree       = 3
	// workRow and tempRow are the rows of the two folders below the header of a table.
	workRow = 1
	tempRow = 2
)

// DiskCall starts the call that reads the disk of the folders that follow it: the free space of each, then the inodes. A df with no inode table
// leaves the second part out. The status is the one of the read of the free space.
const DiskCall = `beehest_df() { df -P -k "$@" && { df -P -i "$@" 2>/dev/null; :; }; }; beehest_df `

// DiskScript is the shell script that reads the disk of a host: the file system of the folder in its argument, and that of TMPDIR of the shell.
const DiskScript = DiskCall + `"$1" ` + model.TempExpr

// UnitTempExpr is the shell word for the temporary folder of a job that is a unit of the user manager: TMPDIR of the manager, which can differ
// from the one of the shell, or /tmp when the manager has none. On a host with no user manager it is the value of the shell.
// systemctl quotes a value with a space or a control character as $'...', with the escapes of C. printf reads each of them but \', so sed makes the
// value a format of printf. The word keeps the name in no shell variable, and writes a line for a folder that is not there.
const UnitTempExpr = `"$(set -- "$(printf -- "$({ systemctl --user show-environment 2>/dev/null || printf 'TMPDIR=%s\n' "$TMPDIR"; } | sed -n '/^TMPDIR=/{
s/^TMPDIR=//
/^\$/!s/\\/\\134/g
/^\$/{
s/^..//
s/.$//
s/\\\\/\\134/g
s/\\\([^abfnrtv01234567]\)/\1/g
}
s/%/%%/g
p
}' | grep . || echo /tmp)")"; test -d "$1" || echo "beehest: TMPDIR of a job on this host names $1, which is not a folder. Make that folder on the host" >&2; printf %s "$1")"`

// UnitDiskScript is DiskScript for a host whose jobs are units of the user manager.
const UnitDiskScript = DiskCall + `"$1" ` + UnitTempExpr

// ParseDisk reads the answer of DiskScript: `df -P -k` of the work folder and then of the temporary folder, and then `df -P -i` of both when
// the df of the host has it.
func ParseDisk(out string) (model.DiskReading, error) {
	lines, inodes := diskTables(model.NonEmptyLines(out))
	if len(lines) != diskLines {
		return model.DiskReading{}, fmt.Errorf("%w: %q", ErrDiskText, model.FirstLine(out))
	}

	work, workMount, workErr := parseFolder(lines[0], lines[1])

	temp, tempMount, tempErr := parseFolder(lines[0], lines[2])
	if err := errors.Join(workErr, tempErr); err != nil {
		return model.DiskReading{}, err
	}

	workFull, tempFull := noInodes(inodes, workRow), noInodes(inodes, tempRow)

	disk := model.DiskReading{FreeBytes: work, Readable: true, NoInodes: workFull}
	if tempMount != workMount {
		disk.TempFolder, disk.TempFreeBytes, disk.TempNoInodes = tempMount, temp, tempFull
	}

	return disk, nil
}

// diskTables splits the lines of the answer into the table of the free space and the table of the inodes. An inode table that does not hold a row for
// each folder is not read.
func diskTables(lines []string) (free, inodes []string) {
	if len(lines) <= diskLines || !strings.HasPrefix(lines[diskLines], "Filesystem") {
		return lines, nil
	}

	if len(lines) != 2*diskLines {
		return lines[:diskLines], nil
	}

	return lines[:diskLines], lines[diskLines:]
}

// noInodes reports whether the row of the inode table has no free inode. A file system that reports no inodes at all, as btrfs does, sets no limit.
func noInodes(table []string, row int) bool {
	if len(table) <= row {
		return false
	}

	header := strings.Fields(table[0])
	words := strings.Fields(table[row])

	if len(header) <= inodeTotal || header[inodeTotal] != inodeHeaderWord || len(words) != diskDataWords {
		return false
	}

	total, err := strconv.ParseUint(words[inodeTotal], 10, 64)

	return err == nil && total > 0 && words[inodeFree] == "0"
}

// inodesLow is the refusal of a file system with no free inode. It is an ErrDiskLow, and it says what frees inodes, which the floor does not.
type inodesLow string

func (low inodesLow) Error() string { return string(low) }

// Is makes the refusal an ErrDiskLow for each reader of the floor.
func (inodesLow) Is(target error) bool { return target == ErrDiskLow }

const errNoInodes = inodesLow("the file system has no free inode, so no new file can be made there. Delete files there")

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
