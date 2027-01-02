package flow

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/inbox"
	"github.com/tobocop2/beehest/internal/ledger"
	trackerstore "github.com/tobocop2/beehest/internal/store"
)

// databaseCheckLimit is the longest that CheckDatabase waits for a Postgres server.
const databaseCheckLimit = 10 * time.Second

// logAdvice is the next step after a log file that did not open.
const logAdvice = "Give your user the right to write this file, or move it away, and a run makes a new one"

// openLog opens the log file at path to append to it. flags adds to the flags of the open.
func openLog(path string, flags int) (*os.File, error) {
	log, err := os.OpenFile(filepath.Clean(path), os.O_APPEND|os.O_WRONLY|flags, logFileMode)
	if err != nil {
		return nil, fmt.Errorf("open the log file: %w. %s", err, logAdvice)
	}

	return log, nil
}

// noFolder reports that state is not a folder that holds files yet or at all. config.CheckStateDir judges such a path.
func noFolder(state string) bool {
	info, err := os.Stat(state)

	return err != nil || !info.IsDir()
}

// CheckLogFile refuses a log file of the state folder state that a run cannot open. It writes nothing and makes no file.
// A path that is no folder passes.
func CheckLogFile(state string) error {
	if noFolder(state) {
		return nil
	}

	path := filepath.Join(state, logFileName)

	// The flag keeps the open of a pipe with no reader from waiting.
	log, err := openLog(path, syscall.O_NONBLOCK)
	switch {
	case err == nil:
		return log.Close()
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	return checkCanMakeLog(path)
}

// checkCanMakeLog refuses the log file at path, which is not there, when a run cannot make it.
func checkCanMakeLog(path string) error {
	// A run follows a link to nothing and makes its target.
	if target, err := os.Readlink(path); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Dir(path) + string(filepath.Separator) + target
		}

		path = target
	}

	if err := unix.Access(filepath.Dir(path), unix.W_OK|unix.X_OK); err != nil {
		return fmt.Errorf("open the log file: create %s: %w. %s", path, err, logAdvice)
	}

	return nil
}

// CheckDatabase refuses a database that the start of a run cannot use, as far as a check that changes nothing can see.
// On Postgres it asks the server, with the words of a run. It takes no lock and makes no table.
// On SQLite it reads the names of the database files in the state folder state, and opens the workflow file for a write without writing to it.
// Call it from a process that holds no SQLite database open: the close of the file drops the POSIX locks of the process. The caller closes the pool of the database.
func CheckDatabase(ctx context.Context, database config.Database, state string) error {
	if database.Postgres() {
		ctx, cancel := context.WithTimeout(ctx, databaseCheckLimit)
		defer cancel()

		_, err := reachDatabase(ctx, database)

		return err
	}

	if noFolder(state) {
		return nil
	}

	return errors.Join(checkWorkflowFile(state),
		trackerstore.CheckSQLiteFile(state, ledger.FileName), trackerstore.CheckSQLiteFile(state, inbox.FileName), trackerstore.CheckSQLiteFile(state, trackerstore.LocalFile))
}

// checkBeside refuses the path of a file that SQLite keeps beside the workflow file, when a run cannot use what is there.
func checkBeside(path string) error {
	info, err := os.Stat(path)

	switch {
	case err == nil && !info.Mode().IsRegular():
		return trackerstore.NotAFile(filepath.Base(path))
	case errors.Is(err, fs.ErrNotExist):
		if _, there := os.Lstat(path); there == nil {
			return fmt.Errorf("%s is a link to nothing. Remove the link", filepath.Base(path))
		}
	}

	return nil
}

// checkWorkflowFile refuses a workflow file that a run cannot write, and a name beside it that is no file or a link to nothing. The library opens it,
// so the store sets no mode on it, and a link with a target is taken.
func checkWorkflowFile(state string) error {
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := checkBeside(filepath.Join(state, databaseFile+suffix)); err != nil {
			return err
		}
	}

	file, err := os.OpenFile(filepath.Clean(filepath.Join(state, databaseFile)), os.O_RDWR|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("cannot open %s: %w. Give your user the right to read and write this file, or move %s", databaseFile, err, trackerstore.Away(databaseFile, inbox.FileName))
	}

	return file.Close()
}
