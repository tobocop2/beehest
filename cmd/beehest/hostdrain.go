package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/user"
	"slices"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// drainTimeout is the time that the change in one work root may take.
const drainTimeout = 30 * time.Second

var (
	errNoSuchBuildHost = errors.New("no project declares the host")
	errNoDrain         = errors.New("beehest status cannot show a drain of it")
)

// drainHost is a build host that a person can drain, and that says whose drain it has.
type drainHost interface {
	host.Host

	Drain(ctx context.Context, note model.DrainNote) error
	Resume(ctx context.Context) error
	DrainNote(ctx context.Context) (model.DrainNote, bool, error)
}

// hostDrains drains and resumes the build hosts of a config. by names the person, and now gives the time of a drain.
type hostDrains struct {
	table adapters
	by    func() string
	now   func() time.Time
}

// person is the login name and the machine of the person who runs the command.
func person() string {
	name, machine := "unknown", "unknown"

	if current, err := user.Current(); err == nil {
		name = cmp.Or(current.Username, name)
	}

	if found, err := os.Hostname(); err == nil {
		machine = cmp.Or(found, machine)
	}

	return name + "@" + machine
}

// Drain writes the note in each work root of the host. A root that is drained already keeps its first note.
func (d hostDrains) Drain(ctx context.Context, cfg config.Config, name, reason string) ([]cli.DrainResult, error) {
	mine := model.ParseDrainNote(model.DrainNote{Since: d.now(), By: d.by(), Reason: reason}.Line())

	return d.eachRoot(ctx, cfg, name, func(ctx context.Context, on drainHost) cli.DrainResult {
		if err := on.Drain(ctx, mine); err != nil {
			return cli.DrainResult{Err: err}
		}

		note, drained, err := on.DrainNote(ctx)

		return cli.DrainResult{Note: note, Drained: drained && note != mine, NoteErr: err}
	})
}

// Resume ends the drain in each work root of the host and returns the note of each drain that it ended. A note that cannot be read does not keep the host closed.
func (d hostDrains) Resume(ctx context.Context, cfg config.Config, name string) ([]cli.DrainResult, error) {
	return d.eachRoot(ctx, cfg, name, func(ctx context.Context, on drainHost) cli.DrainResult {
		note, drained, noteErr := on.DrainNote(ctx)
		if noteErr == nil && !drained {
			return cli.DrainResult{}
		}

		if err := on.Resume(ctx); err != nil {
			return cli.DrainResult{Err: errors.Join(noteErr, err)}
		}

		return cli.DrainResult{Note: note, Drained: drained, NoteErr: noteErr}
	})
}

// eachRoot makes the change for each project that uses the host, and returns one result for each work root. A root that fails does not stop the others.
func (d hostDrains) eachRoot(ctx context.Context, cfg config.Config, name string, change func(context.Context, drainHost) cli.DrainResult) ([]cli.DrainResult, error) {
	hosts, err := d.hostsOf(cfg, name)
	if err != nil {
		return nil, err
	}

	var results []cli.DrainResult

	for _, on := range hosts {
		if result := changeRoot(ctx, on, change); !repeats(results, result) {
			results = append(results, result)
		}
	}

	return results, nil
}

// changeRoot makes the change in the work root of on.
func changeRoot(ctx context.Context, on drainHost, change func(context.Context, drainHost) cli.DrainResult) cli.DrainResult {
	ctx, cancel := context.WithTimeout(ctx, drainTimeout)
	defer cancel()

	root, err := on.WorkRoot(ctx)
	if err != nil {
		return cli.DrainResult{Root: "not known", Err: err}
	}

	result := change(ctx, on)
	result.Root = root

	return result
}

// repeats reports whether the result says no more than an earlier one of the same work root, which two projects share.
func repeats(earlier []cli.DrainResult, result cli.DrainResult) bool {
	return result.Err == nil && slices.ContainsFunc(earlier, func(one cli.DrainResult) bool {
		return one.Err == nil && one.Root == result.Root && (!result.Drained || one.Note == result.Note)
	})
}

// hostsOf builds the host once for each project that declares it. It refuses a name that no project declares and a provider whose drain the status cannot show.
func (d hostDrains) hostsOf(cfg config.Config, name string) ([]drainHost, error) {
	var hosts []drainHost

	for _, project := range projectsOn(cfg, name) {
		on, err := d.drainable(project)
		if err != nil {
			return nil, err
		}

		hosts = append(hosts, on)
	}

	if len(hosts) == 0 {
		return nil, unknownHost(name, hostNames(cfg))
	}

	return hosts, nil
}

// projectsOn lists each project that declares the build host, in name order, with that host as its build host.
func projectsOn(cfg config.Config, name string) []model.Project {
	var projects []model.Project

	for _, key := range slices.Sorted(maps.Keys(cfg.Projects)) {
		if project := cfg.Projects[key].Project; slices.Contains(project.HostedClusters(), name) {
			projects = append(projects, project.On(name))
		}
	}

	return projects
}

// hostNames lists each build host that a project declares, once.
func hostNames(cfg config.Config) []string {
	var names []string

	for _, project := range cfg.Projects {
		names = append(names, project.HostedClusters()...)
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// unknownHost is the refusal of a name that is no build host of the config.
func unknownHost(name string, names []string) error {
	switch {
	case name == config.LocalHost:
		return fmt.Errorf("the host %s is this machine, and a drain keeps no agent off it. Drain a host with the provider ssh: %w", name, errNoDrain)
	case len(names) == 0:
		return fmt.Errorf("%w %s, and no project declares a build host", errNoSuchBuildHost, name)
	}

	return fmt.Errorf("%w %s. The hosts are: %s", errNoSuchBuildHost, name, strings.Join(names, ", "))
}

// drainable builds the build host of the project and checks that its drain can be read back.
func (d hostDrains) drainable(project model.Project) (drainHost, error) { //nolint:ireturn // the adapter of the provider is chosen by the config
	built, err := d.table.buildHost(project)
	if err != nil {
		return nil, err
	}

	on, ok := built.(drainHost)
	if !ok {
		return nil, fmt.Errorf("the host %s has the provider %s, and %w. Drain it with the tool of the provider", project.BuildHost, project.Host.Provider, errNoDrain)
	}

	return on, nil
}
