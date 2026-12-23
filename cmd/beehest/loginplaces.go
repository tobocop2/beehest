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

// loginPlaces is where an agent keeps its login: the login folder, and each folder that holds a login file, the login folder first.
type loginPlaces struct {
	folder  string
	holders []string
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

// closed returns the credential paths of a step with this login: the ones of credentialPaths and each place that a link of the login leads to.
func (l loginPlaces) closed(home string, extra []string) []string {
	return credentialPaths(home, l.folder, slices.Concat(extra, l.linked(home)))
}

// linked returns the real place of each holder that lies behind a link, and of each link in a holder. A link with no target and a loop lead nowhere and give none.
// A place that is or holds the home folder is left out: it would close every path, and the rule of sandbox_read has the home folder already.
func (l loginPlaces) linked(home string) []string {
	var places []string

	for _, holder := range l.holders {
		folder := filepath.Clean(model.ExpandHome(holder, home))
		places = append(append(places, movedFolder(folder, home)...), linkTargets(folder)...)
	}

	return slices.DeleteFunc(places, func(place string) bool { return within(place, home) })
}

// movedFolder returns the real place of folder when folder or a folder between it and the home folder is a link, or none.
func movedFolder(folder, home string) []string {
	above := filepath.Dir(folder)
	if nameInside(home, folder) {
		above = home
	}

	real, err := filepath.EvalSymlinks(folder)
	if err != nil || real == filepath.Join(shell.RealPath(above), strings.TrimPrefix(folder, above)) {
		return nil
	}

	return []string{real}
}

// linkTargets returns the real place of each link that lies directly in folder. A folder that cannot be read gives the links that were read.
func linkTargets(folder string) []string {
	entries, _ := os.ReadDir(folder) //nolint:errcheck // a login folder that does not exist yet has no link

	var targets []string

	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink == 0 {
			continue
		}

		if target, err := filepath.EvalSymlinks(filepath.Join(folder, entry.Name())); err == nil {
			targets = append(targets, target)
		}
	}

	return targets
}

// workNote says why a step cannot start when a link of the login leads into the work folder or to a folder that holds it, or returns "". The sandbox opens the work folder.
func (l loginPlaces) workNote(home, dir string) string {
	place := overlap(dir, l.linked(home))
	if place == "" {
		return ""
	}

	return fmt.Sprintf("The login folder %s has a link to %s, which overlaps the work folder %s. The step did not start. Move the login out of that place.", l.folder, place, dir)
}
