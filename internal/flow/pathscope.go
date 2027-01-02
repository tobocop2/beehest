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

// committedPaths returns the paths that the item changed between the commits start and head. A path that came unchanged with a base of the run is none of them.
type committedPaths func(ctx context.Context, start, head string) ([]string, error)

// changed lists the paths that the item changed since the mark, in its commits and in its folder, whose commit is head. Every path is relative to the root of the repository.
func changed(ctx context.Context, tree proc.Runner, mark startMark, head string, committed committedPaths) ([]string, error) {
	names, err := loose(ctx, tree, mark, head)
	if err != nil || head == mark.Head {
		return names, err
	}

	moved, err := committed(ctx, mark.Head, head)
	if err != nil {
		return nil, fmt.Errorf("list the paths that the commits of the agent changed: %w", err)
	}

	return append(names, moved...), nil
}

// loose lists every tracked change of the folder against its commit head, and every untracked or ignored file that is new, gone or has another size or time since the mark.
// The diff runs with no rename detection, so a rename lists the old path as well as the new one.
func loose(ctx context.Context, tree proc.Runner, mark startMark, head string) ([]string, error) {
	now, err := others(ctx, tree)
	if err != nil {
		return nil, err
	}

	out, err := gitRead(ctx, tree, "diff", "--name-only", "--no-renames", "--ignore-submodules=untracked", "-z", head)
	if err != nil {
		return nil, fmt.Errorf("list the changed paths of the item folder with git diff: %w", err)
	}

	return append(slices.Collect(strings.SplitSeq(out, "\x00")), differ(mark.Seen, now)...), nil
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

// outside lists the changed paths that no glob allows.
func (s scope) outside(ctx context.Context, tree proc.Runner, mark startMark, head string, committed committedPaths) ([]string, error) {
	names, err := changed(ctx, tree, mark, head, committed)
	if err != nil {
		return nil, err
	}

	return s.blocked(names), nil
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

// mergeRepair says what to do about a refused path that the agent did not change by itself.
const mergeRepair = ". If the item and its base both changed one of them, merge the base into the branch of the item by hand, then run the item again"

// check fails when the item, whose folder has the commit head, changed a path that no glob allows since the mark. The message names each path.
func (s scope) check(ctx context.Context, tree proc.Runner, mark startMark, head string, committed committedPaths) error {
	if !s.active() {
		return nil
	}

	bad, err := s.outside(ctx, tree, mark, head, committed)
	if err != nil || len(bad) == 0 {
		return err
	}

	repair := ""
	if head != mark.Head {
		repair = mergeRepair
	}

	return fmt.Errorf("the agent changed %d path(s) outside allow_paths [%s]: %s%s", len(bad), strings.Join(s.patterns, ", "), strings.Join(bad, ", "), repair)
}
