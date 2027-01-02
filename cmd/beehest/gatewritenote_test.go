package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

	for link, target := range map[string]string{
		"cache/cur": "../real", "via": "cache/cur", "above": "cache", "back": "cache/plain/../../real", "far": filepath.Join(r.home, "via"), "store": "store-real", "loop": "loop",
	} {
		require.NoError(t, os.Symlink(target, filepath.Join(r.home, link)))
	}

	return r
}

// both gives the project p the two lists, and the project q the gate_allow_write paths of others.
func (r *sandboxRig) both(read string, write, others []string) {
	r.f.agents.projects = map[string]config.Project{
		"p": {Project: model.Project{Name: "p", Sandbox: model.SandboxOn, BuildHost: config.LocalHost, SandboxRead: []string{read}, GateAllowWrite: write}},
		"q": {Project: model.Project{Name: "q", Sandbox: model.SandboxOn, BuildHost: config.LocalHost, GateAllowWrite: others}},
	}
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

			want := "The project lists the sandbox_read path " + model.ExpandHome(tc.read, r.home) + ", which lies below the gate_allow_write path "
			plan, step := r.planOf(t)
			runner := r.f.agents.runners[0]

			assert.Nil(t, plan)
			assert.Contains(t, step, want)
			assert.Contains(t, step, "List the gate_allow_write folder itself.")
			assert.Contains(t, r.f.agents.readRefusal("p", r.home, runner), want, "the config check")
			require.ErrorContains(t, r.f.agents.gitIn(t.Context(), "p", runner, t.TempDir()), want, "the doctor")

			for who, note := range r.commandNotes(t) {
				assert.Contains(t, note.out, want, who)
				assert.False(t, note.ran, who)
			}
		})
	}
}

func TestSandboxRead_APathThatIsNotBelowAGateAllowWritePathStartsEachStep(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ read, write string }{
		"the same path in both lists":              {"~/cache", "~/cache"},
		"the same link in both lists":              {"~/store", "~/store"},
		"a link to the gate_allow_write folder":    {"~/above", "~/cache"},
		"a folder beside it with a longer name":    {"~/cache-two", "~/cache"},
		"a folder that holds it":                   {"~/dev", "~/dev/cache"},
		"a loop of links":                          {"~/loop", "~/cache"},
		"a gate_allow_write path that is relative": {"~/cache/plain", "cache"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := writeCase(t)
			r.both(tc.read, []string{tc.write}, nil)

			plan, step := r.planOf(t)

			assert.NotNil(t, plan, step)
			assert.Empty(t, r.f.agents.readRefusal("p", r.home, r.f.agents.runners[0]))

			for who, note := range r.commandNotes(t) {
				assert.True(t, note.ran, "%s: %s", who, note.out)
			}
		})
	}
}

func TestSandboxRead_APathIsNotComparedWithARelativeGateAllowWritePath(t *testing.T) {
	t.Parallel()

	project := config.Project{Project: model.Project{GateAllowWrite: []string{"out", "~/cache", "/srv/store"}}}

	assert.Equal(t, []string{"/home/u/cache", "/srv/store"}, gateWritesOf(project, "/home/u"), "a relative path lies in the work folder, not in the folder where beehest runs")
}
