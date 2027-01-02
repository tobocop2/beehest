package main

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// sandboxPlan makes the plan for the sandbox of one run, or returns the reason why the step cannot start with it.
// The shell may read the work folder, the shared git directories of a linked work tree, the read paths of the project, the data file and the output file of the step, and nothing else under the home folder.
// Outside the work folder, the agent may write only the output file of a step that declares outputs. The run spec carries that file, so every launch opens it, and the adapter adds it to the sandbox.
// The folder of the data file is a working directory.
// The credential paths come from the engine list, the project file and the login places of the runners (loginPlaces). The .env files of the work folder, at any depth
// and whether or not they exist yet, are denied by a pattern that the CLI matches when the file is used. The commits carry the git identity of the engine at the work folder.
func (a agents) sandboxPlan(ctx context.Context, request flow.AgentRequest, login loginPlaces, dir string) (agent.SandboxPlan, string) {
	home, err := a.home()
	if err != nil {
		return agent.SandboxPlan{}, noHomeNote
	}

	plan := a.readPlan(request.Project, home, login, dir)
	git := worktree.GitOf(repositoryOf(a.projects), request.Project, a.repos).Runner(dir, proc.DefaultTimeout)
	closed, err := worktree.ClosedPaths(ctx, git, dir, home)
	identity := a.identity(ctx, git)

	if note := cmp.Or(refusedNote(err), login.readNote(a.projects, request.Project, plan.Read, home, plan.Deny), folderNote(plan, a.stepWrites(request, dir)), workLinkNote(plan.ReadFolders, dir), stateNote(home, plan.Deny, login, request.DataFile), workNote(dir, request.NoEdits), login.workNote(home, dir), identityNote(identity, dir, git.ConfigFile())); note != "" {
		return agent.SandboxPlan{}, note
	}

	plan.DenyWrite, plan.DenyWritePatterns = writeLists(dir, closed, request.DataFile, request.NoEdits, a.repos)
	plan = readOnly(plan)
	plan.GitDirs, plan.Read, plan.ReadDirs = sharedGitDirs(a.repos, dir), withData(plan.Read, request.DataFile), dataFolder(request.DataFile)
	plan.Network, plan.Identity = request.Sandbox.Network, identity

	return plan, ""
}

// noHomeNote is the reason of a step whose sandbox cannot be made for want of the home folder.
const noHomeNote = "beehest cannot find the home folder, so the sandbox cannot deny it. The step did not start."

// readPlan is the part of a sandbox plan that the project and the runner give, for any step: what the shell reads and what it never reads.
func (a agents) readPlan(name, home string, login loginPlaces, dir string) agent.SandboxPlan {
	project := a.projects[name]
	read := expandAll(project.SandboxRead, home)

	return agent.SandboxPlan{
		Work: dir, Read: read, ReadFolders: readFolders(read), Deny: withSocket(login.closed(home, project.SandboxDeny), a.env[model.SSHAgentVar]),
		DenyPatterns: envPatterns(dir), DenyPatternsExcept: model.EnvOpenNames(), Developer: a.developer,
	}
}

// writeLists returns the exact write deny paths and the write deny patterns of a plan. Each place that exists is in a list, a link included.
func writeLists(dir string, closed []string, dataFile string, noEdits bool, found gitexec.Repositories) ([]string, []string) {
	return slices.Concat(writeDenies(dir, closed, dataFile, noEdits, found), nestedHooks(dir)), hookPatterns(dir)
}

// skillFile is the file that every skill folder holds.
const skillFile = "SKILL.md"

// skillFolders returns the folder of each skill that the prompt of the step declares, in the skills folder of the config folder of the runner, or why the step cannot start:
// the runner names no config folder, a folder holds no SKILL.md, or a folder holds a link.
func skillFolders(names []string, configDir, home string) ([]string, string) {
	folders := make([]string, 0, len(names))

	for _, name := range names {
		if configDir == "" {
			return nil, fmt.Sprintf("the step names the skill %s, and its runner names no config folder to find the skill in. The step did not start. Set the config folder of the runner.", name)
		}

		folder := filepath.Join(model.ExpandHome(configDir, home), "skills", name)
		if !isFile(filepath.Join(folder, skillFile)) {
			return nil, fmt.Sprintf("the step names the skill %s, and %s holds no %s. The step did not start. Install the skill there, or remove it from the prompt.", name, folder, skillFile)
		}

		if link := linkIn(folder); link != "" {
			return nil, fmt.Sprintf("the step names the skill %s, and its folder holds the link %s. A copy of the skill would keep the link, and its target can be outside the skill. The step did not start. Replace the link with the file it points to.", name, link)
		}

		folders = append(folders, folder)
	}

	return folders, ""
}

// linkIn returns the first symbolic link inside a skill folder, or "" for none. The folder itself may be a link: the copy reads through it.
// A folder that cannot be read is left to the copy: it reads the same tree, and its error stops the launch.
func linkIn(folder string) string {
	found := ""

	_ = fs.WalkDir(os.DirFS(folder), ".", func(name string, entry fs.DirEntry, _ error) error { //nolint:errcheck // an unreadable folder fails the copy instead
		if entry != nil && entry.Type()&fs.ModeSymlink != 0 {
			found = filepath.Join(folder, name)

			return fs.SkipAll
		}

		return nil
	})

	return found
}

// outputNote says why the output file of a step cannot be opened to the file tools, or returns "" when it can. Every launch opens that file by a rule, so the
// glob check runs for every step, with or without a sandbox. The credential check runs for a sandboxed step only: there the rule would open a path the
// sandbox denies. A step with no sandbox can already read every path, and its rule names the one file. Without a home folder the credential paths
// are not known, and only the glob check runs; a sandboxed step then stops in the plan for want of the home folder.
func (a agents) outputNote(request flow.AgentRequest, login loginPlaces) string {
	write := outputWrites(request)
	if len(write) == 0 {
		return ""
	}

	var deny []string

	home, err := a.home()
	if err == nil && request.Sandbox != nil {
		deny = login.closed(home, a.projects[request.Project].SandboxDeny)
	}

	return stateNote(home, deny, login, write...)
}

// outputWrites returns the output file of a step that declares outputs, the one path of the state folder that the agent writes, or none.
func outputWrites(request flow.AgentRequest) []string {
	if len(request.Outputs) == 0 {
		return nil
	}

	return []string{request.OutputFile}
}

// refusedNote says why the closed paths of the work folder cannot be read, or returns "" when they can.
func refusedNote(err error) string {
	if err == nil {
		return ""
	}

	return err.Error() + " The step did not start."
}

// identityNote says why the commits of a sandboxed step would have no author, or returns "". file is the config file of the clone.
func identityNote(identity agent.GitIdentity, dir, file string) string {
	if identity.Name != "" && identity.Email != "" {
		return ""
	}

	return fmt.Sprintf("git has no user.name or no user.email at %s, so a commit in the sandbox has no author. The step did not start. "+
		"Set them in your home folder with git config --global user.email and git config --global user.name.%s", dir, agent.CloneIdentityNote(file))
}

// writeDenies returns the closed paths that the adapter denies for write: the closed paths, less the settings folder of
// the agent CLI, which the CLI writes itself, and less the .git file of a worktree that beehest made, because the engine never reads it. Any other .git file
// stays closed: it names the git folder of a project folder, and the next run reads it.
// A .git that does not exist yet stays in the list, so a step that runs git init finds it closed. The folder of the data file joins the list, so it is read only.
// The work folder of a step with no edits joins it too, so a write by the shell fails at the write. So do the refs of the shared git folder of that folder:
// the checkout of a review is a linked worktree of the lane, and a ref that its shell moved would be a ref of the item under review.
func writeDenies(dir string, closed []string, dataFile string, noEdits bool, found gitexec.Repositories) []string {
	out := make([]string, 0, len(closed)+1)
	if noEdits {
		out = append(out, dir)

		for _, common := range sharedGitDirs(found, dir) {
			out = append(out, filepath.Join(common, "refs"), filepath.Join(common, "packed-refs"))
		}
	}

	for _, path := range closed {
		switch {
		case path == filepath.Join(dir, ".claude"):
		case path == filepath.Join(dir, ".git") && isFile(path) && len(sharedGitDirs(found, dir)) > 0:
		default:
			out = append(out, path)
		}
	}

	return append(out, dataFolder(dataFile)...)
}

func isFile(path string) bool {
	info, err := os.Stat(path)

	return err == nil && !info.IsDir()
}

// patternsPerName is the pattern of a name and the pattern of its contents.
const patternsPerName = 2

// patternDepths is the top level and every depth: the docs of the CLI give no rule for a ** that matches no folder, so the top level is a pattern of its own.
const patternDepths = 2

// hookPatterns returns the patterns that deny write to the places where a hook or an agent setting would run later, outside the sandbox, as the owner:
// the hooks of a git repository, the .husky and .githooks folders, and the settings files and hooks of the agent CLI, at the top of the work folder
// and at every depth. The CLI matches a pattern when a path is used, so a repository that a step makes later is covered. The rest of .claude stays
// writable, because the CLI keeps its own state there. On Linux the sandbox applies the top-level patterns only, so the plan also lists each nested path
// that exists at launch as an exact path (see nestedHooks).
func hookPatterns(dir string) []string {
	names := []string{".git/hooks", ".husky", ".githooks", ".claude/hooks", ".claude/settings*.json"}
	out := make([]string, 0, len(names)*patternsPerName*patternDepths)

	for _, name := range names {
		for _, full := range []string{filepath.Join(dir, name), filepath.Join(dir, "**", name)} {
			out = append(out, full, full+"/**")
		}
	}

	return out
}

// envPatterns returns the patterns of the .env files of the work folder: the top level and every depth.
func envPatterns(dir string) []string {
	return []string{filepath.Join(dir, model.EnvPrefix+"*"), filepath.Join(dir, "**", model.EnvPrefix+"*")}
}

// readNote says why a sandbox_read path cannot start the step, or returns "". A path that is the home folder, holds it, or overlaps a credential path
// would put the credentials back in the read base; a .env file is refused for the same reason. The note names the link of a login that made the path a credential path.
// The sandbox_read and the gate_allow_write paths of the projects are compared too (gateWriteNote). name is the project of the step, and read holds its paths.
func (l loginPlaces) readNote(projects map[string]config.Project, name string, read []string, home string, deny []string) string {
	deny = slices.Concat(deny, l.folders(home))

	for _, path := range read {
		if fault := listedFault(path, home, deny); fault != "" {
			return fmt.Sprintf("The project lists the sandbox_read path %s, which %s%s. The step did not start. Remove the path.", path, fault, l.cause(home, strings.TrimPrefix(fault, overlapFault)))
		}
	}

	return gateWriteNote(projects, name, read, home)
}

// listedFault says why no sandbox may read the path or a path that its links lead through, or returns "" when one may.
func listedFault(path, home string, deny []string) string {
	for _, name := range linkNames(path) {
		if fault := readFault(name, home, deny); fault != "" {
			return fault
		}
	}

	return ""
}

// overlapFault starts the fault of a path that overlaps a credential path. The credential path follows it.
const overlapFault = "overlaps the credential path "

// readFault says why no sandbox may read path, or returns "" when one may. It is the one rule for the sandbox_read paths and for the developer folder.
func readFault(path, home string, deny []string) string {
	switch {
	case within(path, home):
		return "is or holds the home folder"
	case overlap(path, deny) != "":
		return overlapFault + overlap(path, deny)
	case model.EnvPart(path) != "":
		return "reaches " + model.EnvPart(path)
	}

	return ""
}

// withData returns the read paths with the data file of the step, the one path of the state folder that the shell reads. It joins after the check
// of the project paths, which refuses every path under the home folder. A step with no data file keeps the paths as they are.
func withData(read []string, file string) []string {
	if file == "" {
		return read
	}

	return append(read, file)
}

// dataFolder returns the folder of the data file as the one working directory that the step adds, or none for a step with no data file. The folder holds that
// file alone, so the CLI blocks the read of every other file of the state folder, and the plan denies the write of the folder.
func dataFolder(file string) []string {
	if file == "" {
		return nil
	}

	return []string{filepath.Dir(file)}
}

// globCharacters are the characters that make a path of a sandbox rule a pattern.
const globCharacters = `*?[\`

// stateNote says why a file of the state folder that the sandbox opens, the data file or the output file, cannot be opened, or returns "".
// Such a file in a credential path would open that path. The CLI reads its rules as patterns and does not escape them, so a file whose path holds a
// glob character would open more than that file.
func stateNote(home string, deny []string, login loginPlaces, files ...string) string {
	for _, file := range files {
		if note := globNote("The file "+file+" of the state folder", file, "Move the state folder of beehest"); note != "" {
			return note
		}

		if secret := overlap(file, deny); file != "" && secret != "" {
			return fmt.Sprintf("The file %s of the state folder overlaps the credential path %s%s. The step did not start. Move the state folder of beehest out of the credential path.", file, secret, login.cause(home, secret))
		}
	}

	return ""
}

// globNote says why a path that a write rule of the sandbox names cannot hold a glob character, or returns "" when it holds none.
// subject names the path in the text, and move names what to move.
func globNote(subject, path, move string) string {
	at := strings.IndexAny(path, globCharacters)
	if at < 0 {
		return ""
	}

	return fmt.Sprintf("%s holds a glob character, %s (one of %s), so the sandbox would read its path as a pattern. The step did not start. %s to a path with no glob character.",
		subject, path[at:at+1], globCharacters, move)
}

// workNote says why the work folder of a step that may edit cannot get its write rule, or returns "" when it can.
func workNote(dir string, noEdits bool) string {
	if noEdits {
		return ""
	}

	return globNote("The work folder "+dir, dir, "Move the work folder")
}

// boundLinkNote says why a sandboxed step cannot start when a place that the CLI of the adapter binds is a link, or returns "" when none is.
func boundLinkNote(adapter agent.Adapter, dir string) string {
	if adapter == nil {
		return ""
	}

	places := adapter.Profile().Binds
	paths := make([]string, len(places))

	for i, place := range places {
		paths[i] = filepath.Join(dir, place)
	}

	if link := firstLink(paths); link != "" {
		return linkNote(link)
	}

	return ""
}

// planLinkNote says why a sandboxed step cannot start when a place that the plan denies for write is a link, or returns "" when none is.
func planLinkNote(plan agent.SandboxPlan) string {
	if link := firstLink(plan.DenyWrite, plan.DenyWritePatterns); link != "" {
		return linkNote(link)
	}

	return ""
}

// linkNote says why a sandboxed step cannot start when a hook place of the work folder is a link.
func linkNote(path string) string {
	return fmt.Sprintf("The step did not start. %s is a link. A step could replace it with a folder that holds a hook, and git would run that hook later, outside the sandbox. "+
		"Replace the link with a folder or remove it.", path)
}

// markClosed marks each refused edit of a run whose target a deny rule of the sandbox plan covers. A run with no plan has no deny rule.
func markClosed(denials []agent.Denial, box *agent.SandboxPlan) []agent.Denial {
	if box == nil {
		return denials
	}

	for i := range denials {
		denials[i].Closed = denials[i].Edit && deniesWrite(*box, denials[i].Target)
	}

	return denials
}

// deniesWrite says whether a deny rule of the plan covers a write of path: a credential path or a closed path, or a pattern of either.
func deniesWrite(plan agent.SandboxPlan, path string) bool {
	return slices.ContainsFunc(slices.Concat(plan.Deny, plan.DenyWrite, plan.DenyPatterns, plan.DenyWritePatterns), func(rule string) bool { return within(rule, path) })
}

// loginDir returns the folder that holds the login of a runner with the config folder folder: that folder, or the one below it that the profile names.
func loginDir(adapter agent.Adapter, folder string) string {
	if adapter == nil || folder == "" || adapter.Profile().LoginDir == "" {
		return folder
	}

	return filepath.Join(folder, adapter.Profile().LoginDir)
}

// credentialPaths returns the absolute credential paths: the engine list expanded under home, the login folder of the runner and the project additions.
// A path appears once.
func credentialPaths(home, login string, extra []string) []string {
	paths := homeCredentials(home)

	if login != "" {
		paths = append(paths, model.ExpandHome(login, home))
	}

	paths = append(paths, expandAll(extra, home)...)

	slices.Sort(paths)

	return slices.Compact(paths)
}

// withSocket returns the deny paths with the socket of the SSH agent of the engine added. A socket is a file, so the deny list covers it.
// A socket that is a link adds the link and its target. An empty socket adds nothing.
func withSocket(deny []string, socket string) []string {
	if socket == "" {
		return deny
	}

	paths := append(slices.Clone(deny), socket)

	if target, err := filepath.EvalSymlinks(socket); err == nil {
		paths = append(paths, target)
	}

	return slices.Compact(slices.Sorted(slices.Values(paths)))
}

// withoutSocket returns env without the variable of the SSH agent.
func withoutSocket(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(pair string) bool { return strings.HasPrefix(pair, model.SSHAgentVar+"=") })
}

// socketOf returns the socket that env names, or "" when it names none.
func socketOf(env []string) string {
	for _, pair := range env {
		if socket, found := strings.CutPrefix(pair, model.SSHAgentVar+"="); found {
			return socket
		}
	}

	return ""
}

// homeCredentials returns the paths of the engine credential list under home. A pattern with a * stands for the paths that match it.
func homeCredentials(home string) []string {
	var paths []string

	for _, pattern := range model.CredentialPatterns() {
		full := filepath.Join(home, pattern)
		if !strings.Contains(pattern, "*") {
			paths = append(paths, full)

			continue
		}

		paths = append(paths, matching(full)...)
	}

	return paths
}

// matching returns the paths that a glob matches, and none for a pattern that is not valid.
func matching(pattern string) []string {
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}

	return matches
}

// writablePaths resolves the gate_allow_write paths of a project: a relative path starts at the work folder, and ~/ is the home folder.
// A path that is a closed path, a credential path, inside one, or holds one is refused, because it would open a path that the engine keeps closed.
// The check of the names (.git, .claude, .husky, .githooks, .env*) is the one that beehest check runs, so a step and its check agree.
// The paths come back with their links resolved. A path in the work folder that leads out of it is refused.
func writablePaths(paths []string, home, dir string, closed []string) ([]string, string) {
	out := make([]string, 0, len(paths))

	for _, path := range paths {
		real, refusal := writablePath(path, home, dir, closed)
		if refusal != "" {
			return nil, refusal
		}

		out = append(out, real)
	}

	return out, ""
}

// writablePath is writablePaths for one path.
func writablePath(path, home, dir string, closed []string) (string, string) {
	if err := model.CheckAllowWrite([]string{path}); err != nil {
		return "", fmt.Sprintf("%v. The step did not start.", err)
	}

	full := filepath.Clean(model.StartAt(model.ExpandHome(path, home), dir))

	if secret := overlap(full, closed); secret != "" {
		return "", fmt.Sprintf("The project lists the gate_allow_write path %s, which overlaps the protected path %s. The step did not start. Remove the path.", path, secret)
	}

	real := shell.RealPath(full)
	if inside(dir, full) && !inside(shell.RealPath(dir), real) {
		return "", fmt.Sprintf("The gate_allow_write path %s leads out of the work folder through a link. The step did not start. Remove the link.", path)
	}

	return real, ""
}

// overlap returns the protected path that full is, is inside, or holds, or "" when there is none. It tests both directions as within does, and resolves
// full once, because a loop of links is slow to resolve.
func overlap(full string, protected []string) string {
	real := shell.RealPath(full)

	for _, secret := range protected {
		place := shell.RealPath(secret)
		if inside(secret, full) || inside(full, secret) || inside(place, real) || inside(real, place) {
			return secret
		}
	}

	return ""
}

// within reports whether the rule parent covers path, as the names stand and again with every symbolic link resolved. It is the one test of what a
// rule of the sandbox covers. A rule covers its own name and each path below it. A rule with a glob character also covers each path that matches it
// and each path below such a match, as the CLI reads a rule. Names compare without case, because the default disk of the owner may not tell .Git from
// .git. This is stricter than a case-sensitive disk needs, and it is never looser.
func within(parent, path string) bool {
	return inside(parent, path) || inside(shell.RealPath(parent), shell.RealPath(path))
}

func inside(parent, path string) bool {
	rule, name := strings.ToLower(parent), strings.ToLower(path)

	return nameInside(rule, name) || matchInside(rule, filepath.Clean(name))
}

// matchInside reports whether path or a folder above it matches the pattern, by name and with case kept. A pattern that does not parse matches nothing.
func matchInside(pattern, path string) bool {
	for {
		if doublestar.MatchUnvalidated(pattern, path) {
			return true
		}

		up := filepath.Dir(path)
		if up == path {
			return false
		}

		path = up
	}
}

// nameInside reports whether path is parent or lies below it, by name and with case kept. A child named ..x lies below its parent.
func nameInside(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func expandAll(paths []string, home string) []string {
	out := make([]string, len(paths))
	for i, path := range paths {
		out[i] = filepath.Clean(model.ExpandHome(path, home))
	}

	return out
}

// sharedGitDirs returns the common git folder of a linked worktree that a clone in found holds a record of. It reads the records of the clones, never
// the .git file or the commondir file, which a step can write. A clone, and a folder that no clone knows, have none outside themselves.
func sharedGitDirs(found gitexec.Repositories, dir string) []string {
	repo, err := found.Of(dir)
	if err != nil {
		return nil
	}

	return commonOf(repo)
}

// commonOf returns the common git folder of repo when it lies outside its git folder: repo is a linked worktree. A repository with no git folder has none.
func commonOf(repo gitexec.Repository) []string {
	if repo.GitDir == repo.CommonDir {
		return nil
	}

	return []string{repo.CommonDir}
}
