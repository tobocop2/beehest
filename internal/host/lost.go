package host

import (
	"context"
	"log/slog"
	"maps"
	"slices"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// lostMessage is the warning for a commit that a look named and that nothing holds any more.
const lostMessage = "a commit that no remote held is gone from the build host, and no remote of its repository gives it back: the work can be lost"

// holdsScript asks the remote at $1 for the commit $2, into a new repository that it deletes again. Its exit code is 0 only when the remote gives the commit.
// A commit that is below the tip of a branch counts too, so a commit that someone pushed more work on top of is not lost.
const holdsScript = `d=$(mktemp -d) || exit 1; cd "$d" && git init -q --bare . && git -c core.hooksPath=/dev/null fetch -q --depth=1 --no-tags -- "$1" "$2"; ` +
	`s=$?; rm -rf -- "$d"; exit "$s"`

// sightings keeps what the looks of one end of a job named, so a commit that goes away between two looks does not go with no message.
type sightings struct {
	remotes map[string][]string // the URLs of the remotes of each repository, as the look read them
	commits map[string][]string // the commits of each repository that a look found with no remote that holds them
}

// watchSightings makes a scan keep what it names.
func watchSightings(s *scanSettings) {
	s.seen = &sightings{remotes: map[string][]string{}, commits: map[string][]string{}}
}

// WithLostWarnings makes BankFolder and BankAfterJob write a warning to log for each commit that one of their looks named, that its repository
// does not hold at the end, and that no remote gives back. shell is the command line of sh on the host.
func WithLostWarnings(shell proc.Runner, log *slog.Logger) ScanOption {
	return func(s *scanSettings) { s.shell, s.log = shell, log }
}

// sawRemotes records the remotes of a repository, while the repository is there to be asked.
func (s *sightings) sawRemotes(repo string, urls []string) {
	if s != nil {
		s.remotes[repo] = urls
	}
}

// name records the commits of items. An entry of a repository that the look could not read holds no commit.
func (s *sightings) name(items []Unbanked) {
	if s == nil {
		return
	}

	for _, item := range items {
		if item.Commit != "" && !slices.Contains(s.commits[item.Repo], item.Commit) {
			s.commits[item.Repo] = append(s.commits[item.Repo], item.Commit)
		}
	}
}

// warnOfLost writes the warnings of WithLostWarnings. A commit that a push of the look sent to private is not lost.
// A canceled call asks nothing, because no command runs on its context.
func (s scanSettings) warnOfLost(ctx context.Context, git proc.Runner, private string) {
	if s.log == nil {
		return
	}

	for _, repo := range slices.Sorted(maps.Keys(s.seen.commits)) {
		s.warnOfLostIn(ctx, git, repo, private)
	}
}

// warnOfLostIn writes the warnings of one repository. All its commits share one time budget, as its scan does, so a hung remote costs one budget.
func (s scanSettings) warnOfLostIn(ctx context.Context, git proc.Runner, repo, private string) {
	repoCtx, cancel := context.WithTimeout(ctx, s.budget)
	defer cancel()

	for _, commit := range s.seen.commits[repo] {
		if !s.stillThere(repoCtx, git, repo, commit, private) && ctx.Err() == nil {
			s.log.WarnContext(ctx, lostMessage, "repository", repo, "commit", commit)
		}
	}
}

// stillThere reports whether the repository holds the commit, or a remote of it, or private, gives it back.
func (s scanSettings) stillThere(ctx context.Context, git proc.Runner, repo, commit, private string) bool {
	if git.Run(ctx, []string{"-C", repo, "cat-file", "-e", commit + "^{commit}"}).ExitCode == 0 {
		return true
	}

	return slices.ContainsFunc(append(slices.Clip(s.seen.remotes[repo]), private), func(url string) bool {
		return model.RemoteHasHost(url) && s.shell.Run(ctx, []string{"-c", holdsScript, "sh", url, commit}).ExitCode == 0
	})
}
