package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// writeCase is a rig whose home folder holds the folders and the links that the cases of the gate_allow_write rule name.
func writeCase(t *testing.T) *sandboxRig {
	t.Helper()

	r := newSandboxRig(t)
	for _, name := range []string{"cache/plain/in", "cache-two", "real/in", "dev/cache", "store-real/plain"} {
		r.folder(t, name)
	}

	for _, name := range []string{"one.txt", "dev/one.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(r.home, name), nil, 0o600))
	}

	require.NoError(t, os.Link(filepath.Join(r.home, "one.txt"), filepath.Join(r.home, "two.txt")))

	for link, target := range map[string]string{
		"to-none": "none", "to-one": "one.txt", "around": "none/../real", "cache/cur": "../real", "via": "cache/cur", "above": "cache", "back": "cache/plain/../../real", "far": filepath.Join(r.home, "via"), "store": "store-real", "loop": "loop",
	} {
		require.NoError(t, os.Symlink(target, filepath.Join(r.home, link)))
	}

	return r
}

// both gives the project p the two lists, and the project q the gate_allow_write paths of others.
func (r *sandboxRig) both(read string, write, others []string) {
	r.f.agents.projects = map[string]config.Project{"p": both("p", []string{read}, write), "q": both("q", nil, others)}
}

// commandNote is the output of a command and whether it ran.
type commandNote struct {
	out string
	ran bool
}

// commandNotes runs a gate and a sandboxed command of the project p.
func (r *sandboxRig) commandNotes(t *testing.T) map[string]commandNote {
	t.Helper()

	notes := map[string]commandNote{}

	for name, asked := range map[string]*model.Sandbox{"the gate": nil, "the command step": {}} {
		fake := &fakeEnforcer{}
		box := sandboxFor(t, fake, nil)
		box.Projects, box.Home = r.f.agents.projects, r.f.agents.home

		out, _ := box.Asked("p", asked).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
		notes[name] = commandNote{out, fake.argv != nil}
	}

	return notes
}

func TestSandboxRead_APathBelowAGateAllowWritePathStopsEachStepAndEachCheck(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		read          string
		write, others []string
	}{
		"a folder":                                 {read: "~/cache/plain", write: []string{"~/cache"}},
		"a path that does not exist":               {read: "~/cache/absent", write: []string{"~/cache"}},
		"a link":                                   {read: "~/cache/cur", write: []string{"~/cache"}},
		"a path below a link":                      {read: "~/cache/cur/in", write: []string{"~/cache"}},
		"a link outside that leads to the link":    {read: "~/via", write: []string{"~/cache"}},
		"a chain of links":                         {read: "~/far", write: []string{"~/cache"}},
		"a path below a link that leads there":     {read: "~/via/in", write: []string{"~/cache"}},
		"a path below a link to the folder itself": {read: "~/above/plain", write: []string{"~/cache"}},
		"a link that leads in and out again":       {read: "~/back", write: []string{"~/cache"}},
		"a path in another case":                   {read: "~/CACHE/plain", write: []string{"~/cache"}},
		"a gate_allow_write path that is a link":   {read: "~/store-real/plain", write: []string{"~/store"}},
		"the second gate_allow_write path":         {read: "~/cache/plain", write: []string{"~/cache-two", "~/cache"}},
		"a gate_allow_write path of another one":   {read: "~/cache/plain", others: []string{"~/cache"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := writeCase(t)
			r.both(tc.read, tc.write, tc.others)

			r.assertRefused(t, "The project lists the sandbox_read path "+model.ExpandHome(tc.read, r.home)+", which lies below the gate_allow_write path ", "List the gate_allow_write folder itself.")
		})
	}
}

func TestSandboxRead_AGateAllowWritePathThatIsNotAFolderStopsItsProjectBesideASandboxReadPath(t *testing.T) {
	t.Parallel()

	const remove = "Remove the path from one of the lists."

	for name, tc := range map[string]struct{ read, write, next string }{
		"a missing path":                       {"~/none", "~/none", "Make the folder HOME/none."},
		"a missing path in a folder":           {"~/dev/none", "~/dev/none", "Make the folder HOME/dev/none."},
		"a missing path in a missing folder":   {"~/none/in", "~/none/in", "Make the folder HOME/none/in."},
		"a missing path in another case":       {"~/NONE", "~/none", "Make the folder HOME/none."},
		"a missing path in another form":       {"~/caf\u00e8", "~/cafe\u0300", "Make the folder HOME/cafe\u0300."},
		"another missing path in one folder":   {"~/none-two", "~/none", "Make the folder HOME/none."},
		"a missing path that holds the other":  {"~/none", "~/none/in", "Make the folder HOME/none/in."},
		"a link to a missing path":             {"~/to-none", "~/to-none", "Make the folder HOME/none."},
		"a read link to the missing path":      {"~/to-none", "~/none", "Make the folder HOME/none."},
		"a read link through the missing path": {"~/around", "~/none", "Make the folder HOME/none."},
		"a write link to the missing path":     {"~/none", "~/to-none", "Make the folder HOME/none."},
		"a file":                               {"~/one.txt", "~/one.txt", remove},
		"a link to a file":                     {"~/to-one", "~/to-one", remove},
		"a read link to the file":              {"~/to-one", "~/one.txt", remove},
		"a second name of the file":            {"~/two.txt", "~/one.txt", remove},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reader, projects := range map[string]map[string]config.Project{
				"p": {"p": both("p", []string{tc.read}, []string{tc.write})},
				"q": {"p": both("p", nil, []string{tc.write}), "q": both("q", []string{tc.read}, nil)},
			} {
				r := writeCase(t)
				r.f.agents.projects = projects

				r.assertRefused(t, "The project p lists the gate_allow_write path "+model.ExpandHome(tc.write, r.home)+", which is not a folder on this machine",
					"the sandbox_read path "+model.ExpandHome(tc.read, r.home)+" of the project "+reader+".", strings.ReplaceAll(tc.next, "HOME", shell.RealPath(r.home)))
			}
		})
	}
}

func TestSandboxRead_AGateAllowWritePathThatIsNotAFolderStopsNoOtherProject(t *testing.T) {
	t.Parallel()

	r := writeCase(t)
	r.f.agents.projects = map[string]config.Project{"p": both("p", []string{"~/none"}, nil), "q": both("q", nil, []string{"~/none"})}

	r.assertStarts(t)
	assert.Contains(t, r.f.agents.readRefusal("q", r.home, r.f.agents.runners[0]), "Make the folder ")
}

// both is a sandboxed project with the two lists.
func both(name string, read, write []string) config.Project {
	return config.Project{Project: model.Project{Name: name, Sandbox: model.SandboxOn, BuildHost: config.LocalHost, SandboxRead: read, GateAllowWrite: write}}
}

// assertRefused checks that no step, gate and command of the project p starts, and that each of them and each check says the texts.
func (r *sandboxRig) assertRefused(t *testing.T, texts ...string) {
	t.Helper()

	plan, step := r.planOf(t)
	runner := r.f.agents.runners[0]
	err := r.f.agents.gitIn(t.Context(), "p", runner, t.TempDir())
	said := map[string]string{"the step": step, "the config check": r.f.agents.readRefusal("p", r.home, runner), "the doctor": fmt.Sprint(err)}

	for who, note := range r.commandNotes(t) {
		assert.False(t, note.ran, who)
		said[who] = note.out
	}

	assert.Nil(t, plan)

	for who, note := range said {
		for _, text := range texts {
			assert.Contains(t, note, text, who)
		}
	}
}

// assertStarts checks that the step, the gate and the command of the project p start, and that the config check refuses nothing.
func (r *sandboxRig) assertStarts(t *testing.T) {
	t.Helper()

	plan, step := r.planOf(t)

	assert.NotNil(t, plan, step)
	assert.Empty(t, r.f.agents.readRefusal("p", r.home, r.f.agents.runners[0]))

	for who, note := range r.commandNotes(t) {
		assert.True(t, note.ran, "%s: %s", who, note.out)
	}
}

func TestSandboxRead_APathBelowAGateAllowWriteFolderOfAnotherProjectStopsOnlyItsReader(t *testing.T) {
	t.Parallel()

	r := writeCase(t)
	r.f.agents.projects = map[string]config.Project{"p": both("p", nil, []string{"~/cache"}), "q": both("q", []string{"~/cache/plain"}, nil)}

	assert.Empty(t, r.f.agents.readRefusal("p", r.home, r.f.agents.runners[0]))
	assert.Contains(t, r.f.agents.readRefusal("q", r.home, r.f.agents.runners[0]), "which lies below the gate_allow_write path ")
}

func TestSandboxRead_APathThatIsNotBelowAGateAllowWritePathStartsEachStep(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ read, write string }{
		"the same path in both lists":              {"~/cache", "~/cache"},
		"the same link in both lists":              {"~/store", "~/store"},
		"a link to the gate_allow_write folder":    {"~/above", "~/cache"},
		"a folder beside it with a longer name":    {"~/cache-two", "~/cache"},
		"a folder that holds it":                   {"~/dev", "~/dev/cache"},
		"a folder that holds a file":               {"~/dev", "~/dev/one.txt"},
		"a folder that holds a missing path":       {"~/dev", "~/dev/none"},
		"a missing path beside a folder":           {"~/none", "~/cache"},
		"a folder beside a missing path":           {"~/cache", "~/none"},
		"missing paths in two folders":             {"~/none", "~/dev/none"},
		"a file beside another file":               {"~/one.txt", "~/dev/one.txt"},
		"a loop of links":                          {"~/loop", "~/cache"},
		"a gate_allow_write path that is relative": {"~/cache/plain", "cache"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := writeCase(t)
			r.both(tc.read, []string{tc.write}, nil)

			r.assertStarts(t)
		})
	}
}

func TestSandboxRead_APathIsNotComparedWithARelativeGateAllowWritePath(t *testing.T) {
	t.Parallel()

	project := config.Project{Project: model.Project{GateAllowWrite: []string{"out", "~/cache", "/srv/store"}}}

	assert.Equal(t, []string{"/home/u/cache", "/srv/store"}, gateWritesOf(project, "/home/u"), "a relative path lies in the work folder, not in the folder where beehest runs")
}
