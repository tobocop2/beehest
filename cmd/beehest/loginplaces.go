package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/model"
)

// loginPlaces is where the agents of a step and of the other runners keep their logins: the login folder of the runner of the step, and each folder that holds a login file of any of them.
type loginPlaces struct {
	folder  string
	holders []loginHolder
}

// loginHolder is a folder that holds a login file of the runner with the name runner.
type loginHolder struct {
	runner, folder string
}

// loginLink is a link of the login of a runner: its name, which is the login folder itself when the link is that folder or lies above it, and the place where it leads.
type loginLink struct {
	runner, name, place string
}

// loginsOf returns the login places of a step of the runner name with the config folder folder, and after them the ones of each other runner. A runner with no config folder adds none.
func (a agents) loginsOf(name string, adapter agent.Adapter, folder string) loginPlaces {
	login := loginPlacesOf(name, adapter, folder)

	for _, runner := range a.runners {
		if runner.Name == name {
			continue
		}

		other := a.adapter(runner.Agent)
		at, _ := a.configFolder(runner, other)
		login.holders = append(login.holders, loginPlacesOf(runner.Name, other, at).holders...)
	}

	return login
}

// loginPlacesOf returns the login places of the runner name with the config folder folder. The profile names the login files that lie deeper (Seed).
func loginPlacesOf(name string, adapter agent.Adapter, folder string) loginPlaces {
	login := loginDir(adapter, folder)
	if adapter == nil || login == "" {
		return loginPlaces{folder: login}
	}

	holders := []loginHolder{{runner: name, folder: login}}
	for _, file := range adapter.Profile().Seed {
		holders = append(holders, loginHolder{runner: name, folder: filepath.Dir(filepath.Join(folder, file))})
	}

	return loginPlaces{folder: login, holders: slices.Compact(holders)}
}

// closed returns the credential paths of a step with this login: the ones of credentialPaths and each place that a link of a login leads to.
func (l loginPlaces) closed(home string, extra []string) []string {
	places := slices.Clone(extra)
	for _, link := range l.linked(home) {
		places = append(places, link.place)
	}

	return credentialPaths(home, l.folder, places)
}

// linked returns each holder that lies behind a link, and each link in a holder, with its real place. A link with no target and a loop lead nowhere and give none.
// A place that is or holds the home folder is left out: it would close every path, and the rule of sandbox_read has the home folder already.
func (l loginPlaces) linked(home string) []loginLink {
	var links []loginLink

	for _, holder := range l.holders {
		folder := filepath.Clean(model.ExpandHome(holder.folder, home))
		links = append(append(links, movedFolder(holder.runner, folder, home)...), linkTargets(holder.runner, folder)...)
	}

	return slices.DeleteFunc(links, func(link loginLink) bool { return within(link.place, home) })
}

// movedFolder returns the real place of folder when folder or a folder between it and the home folder is a link, or none.
func movedFolder(runner, folder, home string) []loginLink {
	above := filepath.Dir(folder)
	if nameInside(home, folder) {
		above = home
	}

	real, err := filepath.EvalSymlinks(folder)
	if err != nil || real == filepath.Join(shell.RealPath(above), strings.TrimPrefix(folder, above)) {
		return nil
	}

	return []loginLink{{runner: runner, name: folder, place: real}}
}

// linkTargets returns the real place of each link that lies directly in folder. A folder that cannot be read gives the links that were read.
func linkTargets(runner, folder string) []loginLink {
	entries, _ := os.ReadDir(folder) //nolint:errcheck // a login folder that does not exist yet has no link

	var targets []loginLink

	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink == 0 {
			continue
		}

		name := filepath.Join(folder, entry.Name())
		if target, err := filepath.EvalSymlinks(name); err == nil {
			targets = append(targets, loginLink{runner: runner, name: name, place: target})
		}
	}

	return targets
}

// folders returns each folder that holds a login file of a runner. A config folder whose login lies in a folder below it is left out, because it holds other
// files too. So is a folder that is or holds the home folder, which has its own rule.
func (l loginPlaces) folders(home string) []string {
	var folders []string

	for _, holder := range l.holders {
		folder := filepath.Clean(model.ExpandHome(holder.folder, home))
		if !l.hasDeeper(holder) && !within(folder, home) {
			folders = append(folders, folder)
		}
	}

	return folders
}

// hasDeeper reports whether the login of the same runner lies in a folder below the one of holder.
func (l loginPlaces) hasDeeper(holder loginHolder) bool {
	return slices.ContainsFunc(l.holders, func(other loginHolder) bool {
		return other.runner == holder.runner && other.folder != holder.folder && nameInside(holder.folder, other.folder)
	})
}

// cause names the runner and the link of its login that makes secret a credential path, as the end of a sentence, or returns "" when no link leads there.
func (l loginPlaces) cause(home, secret string) string {
	for _, link := range l.linked(home) {
		if link.place == secret {
			return fmt.Sprintf(", because a link of the login of runner %s leads there: %s", link.runner, link.name)
		}
	}

	return ""
}

// workNote says why a step cannot start when a link of a login leads into the work folder or to a folder that holds it, or returns "". The sandbox opens the work folder.
func (l loginPlaces) workNote(home, dir string) string {
	for _, link := range l.linked(home) {
		if overlap(dir, []string{link.place}) != "" {
			return fmt.Sprintf("A link of the login of runner %s, %s, leads to %s, which overlaps the work folder %s. The step did not start. Move the target of the link out of that place.", link.runner, link.name, link.place, dir)
		}
	}

	return ""
}
