package main

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
)

// readFolders returns each folder among the sandbox_read paths by each of its names (linkNames), once each and the listed path first, so a message names
// the path that the project lists.
func readFolders(read []string) []string {
	var folders []string

	for _, path := range slices.DeleteFunc(slices.Clone(read), func(path string) bool { return !isFolder(path) }) {
		for _, name := range linkNames(path) {
			if !slices.Contains(folders, name) {
				folders = append(folders, name)
			}
		}
	}

	return folders
}

// linkNames returns the path, the path that each link of a chain leads to, and the real path. A loop of links ends at its first repeated name.
func linkNames(path string) []string {
	var names []string

	for !slices.Contains(names, path) {
		names = append(names, path)

		target, err := os.Readlink(path)
		if err != nil {
			break
		}

		if !filepath.IsAbs(target) {
			target = filepath.Join(shell.RealPath(filepath.Dir(path)), target)
		}

		path = filepath.Clean(target)
	}

	return append(names, shell.RealPath(path))
}

// absentPaths returns the sandbox_read paths where nothing exists.
func absentPaths(read []string) []string {
	return slices.DeleteFunc(slices.Clone(read), func(path string) bool { return isFolder(path) || isFile(path) })
}

func isFolder(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.IsDir()
}

// readInWork returns the real path of each folder and of each file among the sandbox_read paths that lies in the work folder, where a step may write.
func readInWork(dir string, read []string) (folders, files []string) {
	work := shell.RealPath(dir)

	for _, path := range read {
		real := shell.RealPath(path)

		switch {
		case !inside(work, real):
		case isFolder(real):
			folders = append(folders, real)
		case isFile(real):
			files = append(files, real)
		}
	}

	return folders, files
}

// readOnly returns the plan with each sandbox_read path in the work folder closed to writes.
func readOnly(plan agent.SandboxPlan) agent.SandboxPlan {
	folders, files := readInWork(plan.Work, plan.Read)
	plan.DenyWrite = slices.Concat(plan.DenyWrite, folders, files)
	plan.DenyWritePatterns = slices.Concat(plan.DenyWritePatterns, files)

	return plan
}

// stepWrites returns the places where the step of request writes in the work folder dir, and those where a step of any project writes.
func (a agents) stepWrites(request flow.AgentRequest, dir string) []string {
	return a.writePlaces(slices.Concat([]string{dir}, sharedGitDirs(a.repos, dir), outputWrites(request))...)
}

// writePlaces returns the places where a step of any project writes, and the places of more: for each project the folder of its work folders and the git
// folder of its clone, and the folders of the clones, of the output files and of the temporary folders.
func (a agents) writePlaces(more ...string) []string {
	places := slices.Concat(more, []string{a.clones.Repos, flow.OutputsFolder(a.disk.state), agent.StepTemps()})

	for _, name := range slices.Sorted(maps.Keys(a.projects)) {
		places = append(places, filepath.Join(a.disk.root, model.SafeName(name)), filepath.Join(a.clones.Repos, model.SafeName(name), ".git"))
	}

	return places
}

// folderNote says why a sandbox_read folder of the plan cannot be closed to writes, or returns "" when each can. places are the places where the step writes.
// A listed path that does not exist yet counts, because a step can make it.
func folderNote(plan agent.SandboxPlan, places []string) string {
	for _, folder := range plan.ReadFolders {
		if note := globNote("The sandbox_read folder "+folder, folder, "Move the folder"); note != "" {
			return note
		}
	}

	for _, folder := range slices.Concat(plan.ReadFolders, absentPaths(plan.Read)) {
		real := shell.RealPath(folder)
		for _, place := range places {
			if inside(folder, place) || inside(real, shell.RealPath(place)) {
				return fmt.Sprintf("The project lists the sandbox_read path %s, which is or holds %s, where a step writes. No step may write to a sandbox_read path. The step did not start. "+
					"List only the folders in it that the step reads.", folder, place)
			}
		}
	}

	return ""
}

// workLinkNote says why a step cannot read a folder by a path in its work folder that leads out of it, or returns "". A step could point such a link at any folder.
func workLinkNote(folders []string, dir string) string {
	work := shell.RealPath(dir)

	for _, folder := range folders {
		link, real := filepath.Join(shell.RealPath(filepath.Dir(folder)), filepath.Base(folder)), shell.RealPath(folder)
		if (inside(dir, folder) || inside(work, link)) && !inside(work, real) {
			return fmt.Sprintf("The sandbox_read path %s goes through a link in the work folder to %s. A step can change that link. The step did not start. List %s.", folder, real, real)
		}
	}

	return ""
}

// gateWriteNote says why a sandbox_read path cannot start the step for a gate_allow_write path of one of the projects, or returns "". The same path may be in
// both lists.
func gateWriteNote(projects map[string]config.Project, read []string, home string) string {
	for _, name := range slices.Sorted(maps.Keys(projects)) {
		for _, write := range gateWritesOf(projects[name], home) {
			if at := slices.IndexFunc(read, func(path string) bool { return passesBelow(path, write) }); at >= 0 {
				return fmt.Sprintf("The project lists the sandbox_read path %s, which lies below the gate_allow_write path %s of the project %s, or leads through a path below it. "+
					"The step did not start. List the gate_allow_write folder itself.", read[at], write, name)
			}
		}
	}

	return ""
}

// gateWritesOf returns the gate_allow_write paths of the project that are not relative. A relative path lies in the work folder, which has rules of its own.
func gateWritesOf(project config.Project, home string) []string {
	return slices.DeleteFunc(expandAll(project.GateAllowWrite, home), func(path string) bool { return !filepath.IsAbs(path) })
}

// passesBelow reports whether the system reaches path through a name below the folder, and not only through the folder itself. Names compare without case.
func passesBelow(path, folder string) bool {
	real := strings.ToLower(shell.RealPath(folder))

	return slices.ContainsFunc(namesPassed(path), func(name string) bool {
		name = strings.ToLower(name)

		return name != real && nameInside(real, name)
	})
}

// maxLinks is the most links that namesPassed follows. The system follows fewer, so a path with more opens nothing.
const maxLinks = 255

// namesPassed returns each name that the system reads on its way to the absolute path, in order: each folder above it, and the same for the target of each link.
// The folder that holds a name has its links resolved.
func namesPassed(path string) (names []string) {
	at, rest, links := "/", strings.Split(path, "/"), 0
	for len(rest) > 0 {
		next := filepath.Join(at, rest[0])
		names, rest = append(names, next), rest[1:]

		target, err := os.Readlink(next)
		if err != nil || links == maxLinks {
			at = next

			continue
		}

		if filepath.IsAbs(target) {
			at = "/"
		}

		rest, links = append(strings.Split(target, "/"), rest...), links+1
	}

	return names
}

// closedByLink reports whether a folder above a name of the path (linkNames) is a link in the home folder. The sandbox closes the home folder, so the shell
// cannot follow that link.
func closedByLink(path, home string) bool {
	return slices.ContainsFunc(linkNames(path), func(name string) bool {
		above, in := strings.CutPrefix(filepath.Dir(name), home+string(filepath.Separator))

		return in && shell.RealPath(filepath.Dir(name)) != filepath.Join(shell.RealPath(home), above)
	})
}

// unreadPaths says of each sandbox_read path that an agent with a sandbox of its own cannot read in full why that is so.
func unreadPaths(read []string, home string) []string {
	var texts []string

	for _, path := range read {
		switch {
		case isFolder(path) && closedByLink(path, home):
			texts = append(texts, fmt.Sprintf("sandbox_read lists %s, which lies below a link. The shell of the agent cannot read the folder by that path. List its real path %s.", path, shell.RealPath(path)))
		case isFolder(path):
		case isFile(path):
			texts = append(texts, fmt.Sprintf("sandbox_read lists the file %s. A gate and a command can read it, and the Read tool of the agent cannot. "+
				"To let the agent read it, list its folder %s. A listed folder opens everything in it for reading, so first move the file to a folder with no private file.", path, filepath.Dir(path)))
		default:
			texts = append(texts, fmt.Sprintf("sandbox_read lists %s, which beehest cannot find on this machine, so no step can read it. Make the folder, or remove the path.", path))
		}
	}

	return texts
}

// ownSandbox reports whether the agent of the adapter makes its own sandbox, which opens folders and no single file.
func ownSandbox(adapter agent.Adapter) bool {
	return adapter != nil && adapter.Profile().Sandbox && !adapter.Profile().Confine
}

// unread returns the texts of unreadPaths for the steps of the project on the runner, and none for an agent that beehest confines.
func (a agents) unread(name, home string, runner model.Runner) []string {
	if !ownSandbox(a.adapter(runner.Agent)) {
		return nil
	}

	return unreadPaths(expandAll(a.projects[name].SandboxRead, home), home)
}

// readRefusal says why no sandboxed step of the project starts on the runner for its sandbox_read paths, or returns "".
func (a agents) readRefusal(name, home string, runner model.Runner) string {
	adapter := a.adapter(runner.Agent)
	folder, unknown := a.configFolder(runner, adapter)
	login := a.loginsOf(runner.Name, adapter, folder)
	box := a.readPlan(name, home, login, "")

	return cmp.Or(unknown, login.readNote(a.projects, box.Read, home, box.Deny), folderNote(box, a.writePlaces()))
}

// stepsOf returns what judges the sandbox_read paths of the projects with the runners and the state folder of a run. It starts no step.
func (a adapters) stepsOf(cfg config.Config, env map[string]string) agents {
	steps := agents{projects: cfg.Projects, runners: cfg.Runners, adapter: a.agent, env: env, home: os.UserHomeDir}

	if a.state != nil {
		if state, err := a.state(); err == nil {
			steps.clones.Repos, steps.disk = reposFolder(state), newLocalDisk(cfg.Projects, state)
		}
	}

	return steps
}

// sandboxedProjects returns the names of the projects that have the sandbox on, in order.
func sandboxedProjects(cfg config.Config) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(cfg.Projects)), func(name string) bool { return !cfg.Projects[name].SandboxByDefault() })
}

// sandboxRead returns the check that the config check makes of the sandbox_read paths of each project, with the rules that a step applies at its start.
func sandboxRead(table adapters, env map[string]string) cli.SandboxRead {
	return func(cfg config.Config) (config.Problems, []string) {
		steps := table.stepsOf(cfg, env)

		home, err := steps.home()
		if err != nil {
			return nil, nil // every command that needs the home folder refuses without it
		}

		return steps.readReport(cfg, home)
	}
}

// readReport returns each refusal and each unread path of the sandboxed steps of the projects, in name order, once each.
func (a agents) readReport(cfg config.Config, home string) (config.Problems, []string) {
	var (
		refused config.Problems
		unread  []string
	)

	for _, name := range sandboxedProjects(cfg) {
		for _, runner := range oneOfEachAgent(cfg.Runners) {
			if note := a.readRefusal(name, home, runner); note != "" {
				refused = append(refused, fmt.Errorf("project %s: %s", name, note))

				break
			}

			for _, text := range a.unread(name, home, runner) {
				unread = append(unread, fmt.Sprintf("project %s: %s", name, text))
			}
		}
	}

	return refused, unread
}
