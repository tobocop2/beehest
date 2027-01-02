package link

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	// ControlPersistKey is the key of the ssh and slurm blocks that sets how long an idle ssh connection stays open for the next call.
	ControlPersistKey = "control_persist"
	// DefaultControlPersist is the idle time of a shared connection when the block leaves the key out.
	DefaultControlPersist = 60 * time.Second

	controlFolderName  = "ssh-control"
	controlFolderMode  = 0o700
	maxSocketPath      = 104 // the size of sun_path on macOS, the smallest of the platforms: a path must be shorter, for the NUL byte
	socketNameLength   = 40  // the %C token of ssh: a SHA-1 in hex
	socketSuffixLength = 17  // the dot and 16 characters that ssh adds to the socket path while it connects
	controlMaster      = "ControlMaster=auto"
)

// DecodeControlPersist reads control_persist of the ssh or slurm block named block. A block that leaves the key out gives the default. "0" gives zero, which turns the shared connection off.
// A value that is not a duration, is negative, or is not a whole number of seconds is refused, because ssh reads whole seconds.
func DecodeControlPersist(from *model.Block, block string) (time.Duration, error) {
	text, given := from.Text(ControlPersistKey)
	if !given {
		return DefaultControlPersist, nil
	}

	persist, err := time.ParseDuration(text)
	if err != nil || persist < 0 || persist%time.Second != 0 {
		return 0, Refusal(from.At(), "`host.%s.%s` must be a whole number of seconds such as `60s`, or `0` to open one connection for each call; got `%s`. Fix the value", block, ControlPersistKey, text)
	}

	return persist, nil
}

// controlOptions returns the ssh options that share one connection between the calls of a host: the master starts on the first call and ends after the idle time.
// It returns none when sharing is off, which is a zero idle time or no folder.
func controlOptions(o Options) ([]string, error) {
	if o.ControlPersist == 0 || o.ControlDir == "" {
		return nil, nil
	}

	if strings.ContainsFunc(o.ControlDir, func(r rune) bool { return unicode.IsControl(r) || r == '"' || r == '\\' }) {
		return nil, Refusal(o.At, "the folder for the shared ssh connection %q holds a quote, a backslash or a control character. Set `%s` to `0`, or use another state folder", o.ControlDir, o.key(ControlPersistKey))
	}

	if length := len(o.ControlDir) + 1 + socketNameLength + socketSuffixLength; length >= maxSocketPath {
		return nil, Refusal(o.At, "the folder for the shared ssh connection %q is too long for a socket path (%d bytes, and the limit is %d). Set `%s` to `0`, or set BEEHEST_STATE_DIR to a shorter folder", o.ControlDir, length, maxSocketPath-1, o.key(ControlPersistKey))
	}

	// ssh reads %% as a percent sign in the folder, and the quotes keep a space in the folder in one word.
	path := strings.ReplaceAll(o.ControlDir, "%", "%%") + "/%C"

	return []string{controlMaster, "ControlPersist=" + strconv.Itoa(int(o.ControlPersist/time.Second)), `ControlPath="` + path + `"`}, nil
}

// Share returns the options with the folder of the shared connection made, when the host shares one: the idle time is above zero and the host is not declared "none".
// A host that shares nothing never calls folder, so the state folder stays untouched. A nil folder, or a folder that gives an empty path, shares nothing.
// A refusal of the folder names `control_persist` of the block, because setting it to `0` is the way out.
func (o Options) Share(credentials model.HostCredentials, folder func() (string, error)) (Options, error) {
	if o.ControlPersist == 0 || credentials == model.HostCredentialsNone || folder == nil {
		return o, nil
	}

	dir, err := folder()
	if err != nil {
		return o, Refusal(o.At, "%v. Fix it, or set `%s` to `0` to open one connection for each call", err, o.key(ControlPersistKey))
	}

	o.ControlDir = dir

	return o, nil
}

// ControlFolder makes the folder for the shared ssh connections inside the state folder and returns its path. The folder is a real folder that the user owns, with mode 0700, so no other user can plant a socket in it.
// The error says what is wrong with the folder and gives no advice, because the caller knows the key that turns the sharing off.
func ControlFolder(state string) (string, error) {
	return controlFolder(state, os.Getuid())
}

func controlFolder(state string, uid int) (string, error) {
	dir := filepath.Join(state, controlFolderName)

	err := os.MkdirAll(dir, controlFolderMode)

	var info fs.FileInfo
	if err == nil {
		info, err = os.Lstat(dir)
	}

	if err != nil {
		return "", fmt.Errorf("cannot make the folder %s for the shared ssh connections: %w", dir, err)
	}

	if err = checkControlFolder(dir, info, uid); err != nil {
		return "", err
	}

	return dir, nil
}

// checkControlFolder refuses a folder that is a link, belongs to another user, or has a mode other than 0700.
func checkControlFolder(dir string, info fs.FileInfo, uid int) error {
	// The platform stat type is the only place the owner is recorded.
	stat, hasOwner := info.Sys().(*syscall.Stat_t)

	switch {
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder, so it cannot hold the shared ssh connections", dir)
	case hasOwner && int(stat.Uid) != uid:
		return fmt.Errorf("the folder %s for the shared ssh connections belongs to another user", dir)
	case info.Mode().Perm() != controlFolderMode:
		return fmt.Errorf("the folder %s for the shared ssh connections has mode %04o, and beehest needs 0700 (run: chmod 700 %s)", dir, info.Mode().Perm(), model.ShellQuote(dir))
	}

	return nil
}
