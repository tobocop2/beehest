package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/workflow"
)

// scope is the set of path globs that an agent call may change. A scope with no globs allows every path.
type scope struct {
	patterns []string
	globs    []string
}

// readScope reads the allow_paths argument: a list of globs in the doublestar dialect. A `*` stops at a slash and a `**` crosses it.
// A missing argument gives no scope.
func readScope(v starlark.Value) (scope, error) {
	patterns, globs, err := workflow.AllowList("allow_paths", v)

	return scope{patterns: patterns, globs: globs}, err
}

func (s scope) active() bool { return len(s.globs) > 0 }

func (s scope) allows(name string) bool {
	return workflow.AllowsPath(s.globs, name)
}

// startMark is what an agent call with a scope records when it starts: the commit, and the untracked and ignored files that were already in the
// folder. Each file carries its size and modification time. A folder of a known build cache is one entry that ends with a slash and has an empty value.
//
// For a call that the engine commits, the mark also holds the state of each tracked file that differs from the commit: the hash of its content and its mode.
// The engine commits such a file only when its state is not the state at the start.
type startMark struct {
	Head  string            `json:"head"`
	Seen  map[string]string `json:"seen"`
	Dirty map[string]string `json:"dirty"`
}

// isBuildCache says whether a folder name is one that tools fill by themselves: a write inside one is not a change of the step, so each one is a single entry.
func isBuildCache(name string) bool {
	switch name {
	case ".cache", ".gradle", ".mypy_cache", ".pytest_cache", ".ruff_cache", ".venv", "__pycache__", "node_modules":
		return true
	}

	return false
}

// markStart records the start mark of an agent call with a scope or with a commit by the engine, in a step, so a replay keeps the first one.
// A call with neither records nothing.
func (s *script) markStart(a *agentArgs, name string) error {
	if !a.scope.active() && !a.commits() {
		return nil
	}

	started, err := runStep(s.e, s.ctx, name+"/start", func(ctx context.Context) (stepResult, error) {
		return markNote(ctx, a.git)
	})
	if err != nil {
		return err
	}

	a.start, err = parseMark(started.Note)

	return err
}

// parseMark reads the note that markNote wrote.
func parseMark(note string) (startMark, error) {
	var mark startMark
	if err := json.Unmarshal([]byte(note), &mark); err != nil {
		return startMark{}, fmt.Errorf("read the recorded start of the item folder: %w", err)
	}

	return mark, nil
}

// markNote takes the start mark now and puts it in the note of a step result.
func markNote(ctx context.Context, tree proc.Runner) (stepResult, error) {
	mark, err := takeMark(ctx, tree)
	if err != nil {
		return stepResult{}, err
	}

	note, err := json.Marshal(mark)

	return stepResult{Note: string(note)}, err
}

// takeMark reads the commit and the untracked and ignored entries of the folder now.
func takeMark(ctx context.Context, tree proc.Runner) (startMark, error) {
	head, err := folderHead(ctx, tree)
	if err != nil {
		return startMark{}, err
	}

	seen, err := others(ctx, tree)
	if err != nil {
		return startMark{}, err
	}

	dirty, err := dirtyTracked(ctx, tree)

	return startMark{Head: head, Seen: seen, Dirty: dirty}, err
}

// others maps each untracked file, and each ignored file or build cache folder, of the folder to its stamp. The keys are relative to the root of the repository.
func others(ctx context.Context, tree proc.Runner) (map[string]string, error) {
	out, err := gitRead(ctx, tree, revParse, "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("find the root of the item folder: %w", err)
	}

	return stamps(ctx, tree, strings.TrimSpace(out))
}

// stamps maps each untracked file, and each ignored file or build cache folder, of the repository at root to its stamp.
func stamps(ctx context.Context, tree proc.Runner, root string) (map[string]string, error) {
	seen := map[string]string{}

	for _, ignored := range []bool{false, true} {
		names, listErr := listOthers(ctx, tree, ignored)
		if listErr != nil {
			return nil, listErr
		}

		for _, name := range names {
			if ignored {
				name = collapse(name)
			}

			seen[name] = stamp(root, name)
		}
	}

	return seen, nil
}

// collapse turns a file inside a folder of a known build cache into the entry of that folder, which ends with a slash.
func collapse(name string) string {
	parts := strings.Split(name, "/")
	for i, part := range parts[:len(parts)-1] {
		if isBuildCache(part) {
			return strings.Join(parts[:i+1], "/") + "/"
		}
	}

	return name
}

// stamp is the size and the modification time of a file. A file that git lists and that is gone has the stamp `gone`.
// A build cache folder, which ends with a slash, has an empty stamp.
func stamp(root, name string) string {
	if strings.HasSuffix(name, "/") {
		return ""
	}

	info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		return "gone"
	}

	return strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
}

// listOthers lists the untracked files, or the ignored files.
// The paths end with a NUL byte, so a name with a space or a non-ASCII letter stays whole.
func listOthers(ctx context.Context, tree proc.Runner, ignored bool) ([]string, error) {
	query := []string{"ls-files", "--others", "--exclude-standard", "--full-name", "-z"}
	if ignored {
		query = append(query, "--ignored")
	}

	out, err := gitRead(ctx, tree, append(query, "--", ":/")...)
	if err != nil {
		return nil, fmt.Errorf("list the changed paths of the item folder with git %s: %w", query[0], err)
	}

	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), nil
}

// pathChanges are the paths that differ since a start mark. Every path is relative to the root of the repository.
// committed differ between the commit of the mark and the head. loose differ between the head and the folder, or are untracked or ignored files that are new, gone or have another size or time.
type pathChanges struct {
	committed []string
	loose     []string
}

// changed lists the changes of the folder, whose commit is head, since the mark.
func changed(ctx context.Context, tree proc.Runner, mark startMark, head string) (pathChanges, error) {
	now, err := others(ctx, tree)
	if err != nil {
		return pathChanges{}, err
	}

	committed, err := diffNames(ctx, tree, mark.Head, head)
	if err != nil {
		return pathChanges{}, err
	}

	loose, err := diffNames(ctx, tree, head)

	return pathChanges{committed: committed, loose: append(loose, differ(mark.Seen, now)...)}, err
}

// diffNames lists the paths that differ between two commits, or between one commit and the folder. It runs with no rename detection, so a rename lists the old path as well as the new one.
func diffNames(ctx context.Context, tree proc.Runner, commits ...string) ([]string, error) {
	out, err := gitRead(ctx, tree, append([]string{"diff", "--name-only", "--no-renames", "-z"}, commits...)...)
	if err != nil {
		return nil, fmt.Errorf("list the changed paths of the item folder with git diff: %w", err)
	}

	return slices.Collect(strings.SplitSeq(out, "\x00")), nil
}

// differ lists the entries that are new, gone or have another stamp between two snapshots.
func differ(before, now map[string]string) []string {
	var names []string

	for name, was := range now {
		if stamp, ok := before[name]; !ok || stamp != was {
			names = append(names, name)
		}
	}

	for name := range before {
		if _, ok := now[name]; !ok {
			names = append(names, name)
		}
	}

	return names
}

// baseNames returns those of names whose change between the commits start and head came with a base of the run and with nothing else. With an error it can still return names.
type baseNames func(ctx context.Context, start, head string, names []string) ([]string, error)

// outside lists the changed paths that no glob allows and that did not come with a base. unread says why a base could not be compared: the list can then hold files of that base.
func (s scope) outside(ctx context.Context, tree proc.Runner, mark startMark, head string, from baseNames) (bad []string, unread, err error) {
	all, err := changed(ctx, tree, mark, head)
	if err != nil {
		return nil, nil, err
	}

	loose := s.blocked(all.loose)
	committed := slices.DeleteFunc(s.blocked(all.committed), func(name string) bool { return slices.Contains(loose, name) })

	if len(committed) > 0 {
		var came []string

		came, unread = from(ctx, mark.Head, head, committed)
		committed = slices.DeleteFunc(committed, func(name string) bool { return slices.Contains(came, name) })
	}

	return s.blocked(append(loose, committed...)), unread, nil
}

// blocked lists the names that no glob allows, sorted and with no repeat.
func (s scope) blocked(names []string) []string {
	var bad []string

	for _, name := range names {
		if name != "" && !s.allows(name) && !slices.Contains(bad, name) {
			bad = append(bad, name)
		}
	}

	slices.Sort(bad)

	return bad
}

// check fails when the folder, whose commit is head, changed a path that no glob allows and that did not come with a base. The message names each path.
func (s scope) check(ctx context.Context, tree proc.Runner, mark startMark, head string, from baseNames) error {
	if !s.active() {
		return nil
	}

	bad, unread, err := s.outside(ctx, tree, mark, head, from)
	if err != nil || len(bad) == 0 {
		return err
	}

	refused := fmt.Errorf("the agent changed %d path(s) outside allow_paths [%s]: %s", len(bad), strings.Join(s.patterns, ", "), strings.Join(bad, ", "))
	if unread != nil {
		return fmt.Errorf("%w. beehest could not compare them with the base, so the list can hold files that came with the base: %w", refused, unread)
	}

	return refused
}
