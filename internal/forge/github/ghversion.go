package github

import (
	"context"
	"regexp"

	"golang.org/x/mod/semver"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// minGh is the oldest gh that has each command and flag of gh itself that beehest uses; gh stack is an extension. The newest of them is gh issue create --parent.
const minGh = "2.94.0"

// ghVersion reads the version of the first line of `gh --version`: `gh version <x.y.z> (<date>)`. A suffix of a package build is left out.
var ghVersion = regexp.MustCompile(`^gh version v?(\d+\.\d+\.\d+)`)

// RequireGh refuses a gh older than minGh. run is the gh of this machine.
func RequireGh(ctx context.Context, run proc.Runner) error {
	done := run.Run(ctx, []string{"--version"})
	if done.ExitCode != 0 {
		return refused(done, "cannot run `gh --version`. beehest needs gh %s or newer. Repair or reinstall gh, or put another gh first on the PATH", minGh)
	}

	found := ghVersion.FindStringSubmatch(done.Stdout)
	if found == nil {
		return forge.Refuse("beehest needs gh %s or newer; cannot read a version from %q. Upgrade gh, or put a newer gh first on the PATH", minGh, cut(model.FirstLine(done.Stdout)))
	}

	if semver.Compare("v"+found[1], "v"+minGh) < 0 {
		return forge.Refuse("beehest needs gh %s or newer; found %s. Upgrade gh, or put a newer gh first on the PATH", minGh, found[1])
	}

	return nil
}
