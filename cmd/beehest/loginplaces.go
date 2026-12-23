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
	holders []string
}

// loginLink is a link of a login: its name, which is the login folder itself when the link is that folder or lies above it, and the place where it leads.
type loginLink struct {
	name, place string
}

// loginsOf returns the login places of a step whose runner has the config folder folder, with the ones of each other runner. A runner with no config folder adds none.
func (a agents) loginsOf(adapter agent.Adapter, folder string) loginPlaces {
	login := loginPlacesOf(adapter, folder)

	for _, runner := range a.runners {
		other := a.adapter(runner.Agent)
		at, _ := a.configFolder(runner, other)
		login.holders = append(login.holders, loginPlacesOf(other, at).holders...)
	}

	slices.Sort(login.holders)
	login.holders = slices.Compact(login.holders)

	return login
}

// loginPlacesOf returns the login places of a runner with the config folder folder. The profile names the login files that lie deeper (Seed).
func loginPlacesOf(adapter agent.Adapter, folder string) loginPlaces {
	login := loginDir(adapter, folder)
	if adapter == nil || login == "" {
		return loginPlaces{folder: login}
	}

	holders := []string{login}
	for _, file := range adapter.Profile().Seed {
		holders = append(holders, filepath.Dir(filepath.Join(folder, file)))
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
		folder := filepath.Clean(model.ExpandHome(holder, home))
		links = append(append(links, movedFolder(folder, home)...), linkTargets(folder)...)
	}

	return slices.DeleteFunc(links, func(link loginLink) bool { return within(link.place, home) })
}

// movedFolder returns the real place of folder when folder or a folder between it and the home folder is a link, or none.
func movedFolder(folder, home string) []loginLink {
	above := filepath.Dir(folder)
	if nameInside(home, folder) {
		above = home
	}

	real, err := filepath.EvalSymlinks(folder)
	if err != nil || real == filepath.Join(shell.RealPath(above), strings.TrimPrefix(folder, above)) {
		return nil
	}

	return []loginLink{{name: folder, place: real}}
}

// linkTargets returns the real place of each link that lies directly in folder. A folder that cannot be read gives the links that were read.
func linkTargets(folder string) []loginLink {
	entries, _ := os.ReadDir(folder) //nolint:errcheck // a login folder that does not exist yet has no link

	var targets []loginLink

	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink == 0 {
			continue
		}

		name := filepath.Join(folder, entry.Name())
		if target, err := filepath.EvalSymlinks(name); err == nil {
			targets = append(targets, loginLink{name: name, place: target})
		}
	}

	return targets
}

// cause names the link of a login that makes secret a credential path, as the end of a sentence, or returns "" when no link leads there.
func (l loginPlaces) cause(home, secret string) string {
	for _, link := range l.linked(home) {
		if link.place == secret {
			return ", because a link of a login leads there: " + link.name
		}
	}

	return ""
}

// workNote says why a step cannot start when a link of a login leads into the work folder or to a folder that holds it, or returns "". The sandbox opens the work folder.
func (l loginPlaces) workNote(home, dir string) string {
	for _, link := range l.linked(home) {
		if overlap(dir, []string{link.place}) != "" {
			return fmt.Sprintf("A link of a login, %s, leads to %s, which overlaps the work folder %s. The step did not start. Move the target of the link out of that place.", link.name, link.place, dir)
		}
	}

	return ""
}
