package host

import (
	"context"
	"log/slog"
	"maps"
	"slices"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// lostMessage is the warning for a commit that a look named and that nothing holds any more: the repository and each remote answered that they do not hold it.
const lostMessage = "a commit that no remote held is gone from the build host, and no remote of its repository gives it back: the work can be lost"

// unaskedMessage is the warning for a commit that is gone from the repository when a remote did not answer, so that remote can hold it.
const unaskedMessage = "a commit that no remote held is gone from the build host, and a remote of its repository could not be asked for it: the work can be lost"

// The answers of hasScript and holdsScript. Any other exit code, such as 255 of ssh for a dropped link or the code of a call that ran out of time, is no answer.
const (
	answerHolds    = 0
	answerHoldsNot = 4
)

// hasScript asks the repository at $1 for the commit $2. A folder that is gone holds nothing. A repository that is there and cannot be read gives no answer:
// git looks for it in that folder only, so no repository above the folder answers in its place. The commit is not there only when git reports the object
// as missing and nothing else, and every file of the object folders, the borrowed ones too, can be read. git reports a pack that it cannot read as missing.
// The limit of that search goes to each git through env as an argument, because dash 0.5.13 in the C locale can change a letter such as "ü" in the
// value of a variable that it sets from an argument.
const hasScript = ThereScript + `there "$1" || exit 4; set -- "$1" "$2" "${1%/*}"; cd "$1" && env GIT_CEILING_DIRECTORIES="$3" git rev-parse --git-dir >/dev/null 2>&1 || exit 3
case "$(echo "$2" | env GIT_CEILING_DIRECTORIES="$3" git cat-file --batch-check 2>&1)" in "$2 commit "*) exit 0 ;; "$2 missing") ;; *) exit 3 ;; esac
test -z "$({ env GIT_CEILING_DIRECTORIES="$3" git rev-parse --git-path objects; env GIT_CEILING_DIRECTORIES="$3" git -c core.quotePath=false count-objects -v | sed -n 's/^alternate: //p'; } | tr '\n' '\0' | xargs -0 -I{} find -H {} \( ! -readable -o -type d ! -executable \) -print 2>&1)" || exit 3
exit 4`

// holdsScript asks the remote at $1 for the commit $2, into a new repository that it deletes again. The repository takes the object format of the commit.
// The remote does not hold the commit only when it says so: a fetch that fails for any other reason, such as a full disk, is no answer.
// A commit that is below the tip of a branch counts too, so a commit that someone pushed more work on top of is not lost.
const holdsScript = `d=$(mktemp -d) || exit 3; s=3; cd "$d" && git init -q --bare $([ ${#2} = 64 ] && echo --object-format=sha256) . && ` +
	`{ out=$(LC_ALL=C git -c core.hooksPath=/dev/null fetch -q --depth=1 --no-tags -- "$1" "$2" 2>&1) && s=0 || case $out in *"not our ref $2"*) s=4 ;; esac; }; ` +
	`rm -rf -- "$d"; exit "$s"`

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
// answers it does not hold at the end, and that no remote gives back. shell is the command line of sh on the host.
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
func (s scanSettings) warnOfLost(ctx context.Context, private string) {
	if s.log == nil {
		return
	}

	for _, repo := range slices.Sorted(maps.Keys(s.seen.commits)) {
		s.warnOfLostIn(ctx, repo, private)
	}
}

// warnOfLostIn writes the warnings of one repository. All its commits share one time budget, as its scan does, so a hung remote costs one budget.
// The repository is asked about all its commits before any remote, so a hung remote takes no time from those questions.
func (s scanSettings) warnOfLostIn(ctx context.Context, repo, private string) {
	repoCtx, cancel := context.WithTimeout(ctx, s.budget)
	defer cancel()

	var gone []string

	for _, commit := range s.seen.commits[repo] {
		if s.ask(repoCtx, hasScript, repo, commit) == answerHoldsNot {
			gone = append(gone, commit)
		}
	}

	for _, commit := range gone {
		message := s.warningFor(repoCtx, repo, commit, private)
		if message != "" && ctx.Err() == nil {
			s.log.WarnContext(ctx, message, "repository", repo, "commit", commit)
		}
	}
}

// warningFor returns the warning for a commit that is gone from its repository, or nothing when a remote of it, or private, gives the commit back.
func (s scanSettings) warningFor(ctx context.Context, repo, commit, private string) string {
	message := lostMessage

	for _, url := range append(slices.Clip(s.seen.remotes[repo]), private) {
		if !model.RemoteHasHost(url) {
			continue
		}

		switch s.ask(ctx, holdsScript, url, commit) {
		case answerHolds:
			return ""
		case answerHoldsNot:
		default:
			message = unaskedMessage
		}
	}

	return message
}

// ask runs one of the two scripts on the host and returns its exit code.
func (s scanSettings) ask(ctx context.Context, script, where, commit string) int {
	return s.shell.Run(ctx, []string{"-c", script, "sh", where, commit}).ExitCode
}
