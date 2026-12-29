package host

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// maxLooks is the most times that the look at the end of a job reads the host before its refusal stands.
const maxLooks = 3

// liveFoldersScript prints each job folder right below its argument whose job runs, with a NUL after each. A job holds flock(1) on its folder for as long as it lives.
// The lock that it asks for is shared, so two looks at one time do not take each other for a job. Exit code 1 of flock is the only answer that says that a job holds the lock.
// A folder with no marker is never asked: its job can be about to take the lock. The shell enters the folder first, because dash can change a name with a character that is not ASCII in a redirect.
const liveFoldersScript = `for d in "$1"/*/; do d=${d%/}; [ -f "$d/` + model.JobMarker + `" ] || continue; ` +
	`( cd "$d" && { flock -n -s 8; [ $? = 1 ]; } 8<. ) 2>/dev/null && printf '%s\0' "$d"; done; :`

// BankAfterJob banks the work below root when a job that has no folder of its own ends. It reads the root as BankAll does, with two differences,
// because other jobs run and end during the look:
//   - A job folder whose job runs is left out: that job answers for its work. The locks are read before the list, which does not enter a folder whose lock is
//     held then, and again after the scan, for a job that started in between.
//   - A refusal stands only when a new look refuses too, so a folder that goes away during a look is no refusal.
//
// Work that no running job answers for, and a repository that stays and cannot be read, are a refusal. shell is the command line of sh on the host.
// A caller that stops the host uses Teardown, which leaves nothing out.
func BankAfterJob(ctx context.Context, git, find, shell proc.Runner, root, private string, opts ...ScanOption) error {
	return lookAgain(ctx, git, private, opts, func(scan scanSettings) error {
		repos, err := findRepos(ctx, find, root, liveFolders(ctx, shell, root))
		if err != nil {
			return err
		}

		missing, err := banked(ctx, git, scan, repos, nil)
		if err != nil || len(missing) == 0 {
			return err
		}

		return settle(ctx, git, scan, withoutLive(missing, liveFolders(ctx, shell, root)), private)
	})
}

// lookAgain runs look until it passes, finds no repository, or refuses twice in a row for the same reason, and at most maxLooks times.
// A commit that one look named and that is gone at the end gets a warning, if WithLostWarnings asks for one.
func lookAgain(ctx context.Context, git proc.Runner, private string, opts []ScanOption, look func(scanSettings) error) error {
	scan := newScan(opts)
	scan.seen = &sightings{remotes: map[string][]string{}}

	defer scan.warnOfLost(ctx, git, private)

	var last error

	for range maxLooks {
		err := look(scan)
		if err == nil || errors.Is(err, ErrNoRepos) || ctx.Err() != nil {
			return err
		}

		if last != nil && err.Error() == last.Error() {
			return err
		}

		last = err
	}

	return last
}

// liveFolders lists the job folders below root whose job runs. A host that does not answer names none, so the work in them is reported.
func liveFolders(ctx context.Context, shell proc.Runner, root string) []string {
	result := shell.Run(ctx, []string{"-c", liveFoldersScript, "sh", root})
	if result.ExitCode != 0 {
		return nil
	}

	var folders []string

	for _, folder := range strings.Split(result.Stdout, "\x00") {
		if folder != "" {
			folders = append(folders, path.Clean(folder))
		}
	}

	return folders
}

// withoutLive returns the items whose repository is in none of the folders.
func withoutLive(items []Unbanked, folders []string) []Unbanked {
	return slices.DeleteFunc(items, func(item Unbanked) bool {
		return slices.ContainsFunc(folders, func(folder string) bool { return strings.HasPrefix(path.Clean(item.Repo)+"/", folder+"/") })
	})
}
