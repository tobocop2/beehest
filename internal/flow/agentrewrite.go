package flow

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
)

// commitObjectFile is the file in the folder of the output file that holds the commit object that the engine writes.
const commitObjectFile = "commit-object"

// emptySubject is the subject of a commit whose first line is gone. It takes the name of the step.
const emptySubject = "chore: commit of step %s"

// The git commands that the rewrite uses more than once.
const (
	updateRef  = "update-ref"
	forEachRef = "for-each-ref"
)

// attributionTrailer matches the first line of a trailer that names an agent as an author. The lines that continue it belong to it.
func attributionTrailer() *regexp.Regexp {
	return regexp.MustCompile(`(?i)^\s*(co-authored-by|claude-session)\s*:`)
}

// attributionLink matches a line that is only the link of the tool that made the text. A line with other words is text of a person.
func attributionLink() *regexp.Regexp {
	return regexp.MustCompile(`(?i)^\s*(\x{1F916}\s*)?generated with \[[^\]]*\]\([^)]*\)\s*$`)
}

// attributed reports whether a line of a message names an agent or its tool as an author.
func attributed(line string) bool {
	return attributionTrailer().MatchString(line) || attributionLink().MatchString(line)
}

// continues reports whether a line goes on with the trailer before it: it starts with a blank and holds text.
func continues(line string) bool {
	return strings.TrimLeft(line, " \t") != line && strings.TrimSpace(line) != ""
}

// ownLines returns the lines of a message without its attribution lines.
func ownLines(lines []string) []string {
	var kept []string

	trailer := false

	for _, line := range lines {
		if trailer && continues(line) {
			continue
		}

		trailer = attributionTrailer().MatchString(line)
		if !attributed(line) {
			kept = append(kept, line)
		}
	}

	return kept
}

// messageLine matches one line of a message with its line end.
func messageLine() *regexp.Regexp { return regexp.MustCompile(`[^\r\n]*(\r\n|\r|\n)|[^\r\n]+$`) }

// signer returns the name and the email that the engine commits with, as git writes them in a commit: those that the run recorded, or those of the clone
// now for a record that holds none, and those of the engine when one of the two is empty.
func (a agentArgs) signer(ctx context.Context) (agent.GitIdentity, error) {
	identity := a.identity
	if identity == nil {
		read := a.readIdentity(ctx)
		identity = &read
	}

	if identity.Name == "" || identity.Email == "" {
		return agent.GitIdentity{Name: EngineName, Email: EngineEmail}, nil
	}

	return a.asGitWrites(ctx, *identity)
}

// asGitWrites returns the identity as git writes it in a commit: git trims some characters of a name, and a name of those characters only is empty.
func (a agentArgs) asGitWrites(ctx context.Context, identity agent.GitIdentity) (agent.GitIdentity, error) {
	out, err := gitRead(ctx, a.git, "-c", "user.name="+identity.Name, "-c", "user.email="+identity.Email, "var", "GIT_COMMITTER_IDENT")
	if err != nil {
		return agent.GitIdentity{}, fmt.Errorf("read the name and the email of the clone: %w. Set `git config user.name` and `git config user.email` in the clone", err)
	}

	name, rest, _ := strings.Cut(out, " <")
	email, _, _ := strings.Cut(rest, ">")

	return agent.GitIdentity{Name: name, Email: email}, nil
}

// writeCommits writes each commit of HEAD that is on no remote and whose message holds an attribution line again, with the commits above it, moves HEAD to
// the new commits and returns the new head. start is the start head of the call, or empty. A written commit holds no such line, so a run of it after a stop
// makes nothing new.
func (a agentArgs) writeCommits(ctx context.Context, head, start string) (string, error) {
	commits, err := a.newCommits(ctx, head, start)
	if err != nil {
		return "", err
	}

	written, err := a.rewriteEach(ctx, commits)
	if err != nil {
		return "", err
	}

	tip := cmp.Or(written[head], head)
	if tip == head {
		return head, nil
	}

	return tip, a.moveHead(ctx, head, tip)
}

// newCommits lists the commits of head that are on no remote and not on the base, parents first. In a clone with no remote ref and no base, start is the
// floor in their place, and with no start no commit can be told from the history of the project.
func (a agentArgs) newCommits(ctx context.Context, head, start string) ([]string, error) {
	floor, found, err := a.floor(ctx, start)
	if err != nil || !found {
		return nil, err
	}

	out, err := gitRead(ctx, a.git, append([]string{"rev-list", "--topo-order", "--reverse", "--ignore-missing", head, "--not", "--remotes"}, floor...)...)
	if err != nil {
		return nil, fmt.Errorf("list the new commits of the item folder: %w", err)
	}

	return strings.Fields(out), nil
}

// floor returns the commits under which, besides those of the remotes, the engine writes nothing: the base, or start in a clone with no remote ref and no
// base. found is false when there is no floor at all.
func (a agentArgs) floor(ctx context.Context, start string) (commits []string, found bool, err error) {
	remote, err := gitRead(ctx, a.git, forEachRef, "--count=1", "--format=%(refname)", "refs/remotes")
	if err != nil {
		return nil, false, fmt.Errorf("list the refs of the item folder: %w", err)
	}

	held, err := a.holdsBase(ctx)

	switch {
	case err != nil:
		return nil, false, err
	case held:
		return []string{a.base}, true, nil
	case strings.TrimSpace(remote) != "":
		return nil, true, nil
	case start != "":
		return []string{start}, true, nil
	default:
		return nil, false, nil
	}
}

// holdsBase reports whether the call has a base and the item folder holds it.
func (a agentArgs) holdsBase(ctx context.Context) (bool, error) {
	if a.base == "" {
		return false, nil
	}

	out, err := gitRead(ctx, a.git, "rev-parse", "--revs-only", a.base)
	if err != nil {
		return false, fmt.Errorf("read the base %s of the item folder: %w", a.base, err)
	}

	return strings.TrimSpace(out) != "", nil
}

// moveHead moves HEAD from the head of the agent to the commit that the engine wrote.
func (a agentArgs) moveHead(ctx context.Context, from, to string) error {
	if _, err := git(ctx, a.git, updateRef, "-m", "beehest: remove the attribution lines of the agent", "HEAD", to, from); err != nil {
		return fmt.Errorf("move HEAD of the item folder to the commits that the engine wrote: %w", err)
	}

	return nil
}

// rewriteEach writes the commits of the list, which holds parents first, and maps the old id of each commit that changes to its new id.
func (a agentArgs) rewriteEach(ctx context.Context, commits []string) (map[string]string, error) {
	written := map[string]string{}

	for _, commit := range commits {
		id, err := a.rewrite(ctx, commit, written)
		if err != nil {
			return nil, fmt.Errorf("write the commit %s again: %w", commit, err)
		}

		if id != "" {
			written[commit] = id
		}
	}

	return written, nil
}

// rewrite stores the engine form of one commit and returns its id, or an empty id for a commit that does not change.
func (a agentArgs) rewrite(ctx context.Context, commit string, written map[string]string) (string, error) {
	raw, err := gitRead(ctx, a.git, "cat-file", "commit", commit)
	if err != nil {
		return "", err
	}

	object := engineObject(raw, written, fmt.Sprintf(emptySubject, a.step))
	if object == raw {
		return "", nil
	}

	return a.storeCommit(ctx, object)
}

// storeCommit stores the commit object in the item folder and returns its id.
func (a agentArgs) storeCommit(ctx context.Context, object string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(a.file), outputsMode); err != nil {
		return "", fmt.Errorf("make the folder of the output file: %w", err)
	}

	file := filepath.Join(filepath.Dir(a.file), commitObjectFile)
	if err := os.WriteFile(file, []byte(object), dataMode); err != nil {
		return "", fmt.Errorf("write the commit object: %w", err)
	}

	out, err := git(ctx, a.git, "hash-object", "-t", "commit", "-w", "--no-filters", file)

	return strings.TrimSpace(out), err
}

// engineObject is the commit object that the engine writes for the object raw: its parents as written maps them and its message with no attribution line.
// It is raw when neither changes.
func engineObject(raw string, written map[string]string, subject string) string {
	headers, message, _ := strings.Cut(raw, "\n\n")
	lines := strings.Split(headers, "\n")
	cleaned := cleanMessage(message, subject)
	changed := mapParents(lines, written)

	if cleaned != message {
		changed = true
	}

	if !changed {
		return raw
	}

	return unsigned(lines) + "\n" + cleaned
}

// mapParents sets each parent line of the headers to the new id of a written parent, and reports whether one changed.
func mapParents(lines []string, written map[string]string) (changed bool) {
	for i, line := range lines {
		if parent, ok := strings.CutPrefix(line, parentKeyword+" "); ok && written[parent] != "" {
			lines[i], changed = parentKeyword+" "+written[parent], true
		}
	}

	return changed
}

// unsigned is the headers without the signature and the merge tag, which are those of the old object.
func unsigned(lines []string) string {
	var headers strings.Builder

	dropped := false

	for _, line := range lines {
		key, _, _ := strings.Cut(line, " ")
		// A line that starts with a space goes on with the header before it.
		if key != "" {
			dropped = key == "gpgsig" || key == "gpgsig-sha256" || key == "mergetag"
		}

		if !dropped {
			headers.WriteString(line + "\n")
		}
	}

	return headers.String()
}

// cleanMessage is message without its attribution lines. When the first line is one of them, or no text is left, subject is the first line. A message with
// no such line is returned as it is.
func cleanMessage(message, subject string) string {
	lines := messageLine().FindAllString(message, -1)
	kept := ownLines(lines)

	if len(kept) == len(lines) {
		return message
	}

	text := strings.TrimRight(strings.Join(kept, ""), "\r\n")

	switch {
	case strings.TrimSpace(text) == "":
		return subject + "\n"
	case attributed(lines[0]):
		return subject + "\n\n" + strings.TrimLeft(text, "\r\n") + "\n"
	default:
		return text + "\n"
	}
}
