package sandbox_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/sandbox"
)

// A folder inside an .app bundle opens the bundle too, and every folder opens the preferences file.
func TestWithDeveloper_OpensTheFolderItsBundleAndThePreferencesForReadsOnly(t *testing.T) {
	t.Parallel()

	const preferences = "/Library/Preferences/com.apple.dt.Xcode.plist"

	for name, test := range map[string]struct {
		folder string
		reads  []string
	}{
		"xcode":                             {"/Applications/Xcode.app/Contents/Developer", []string{"/Applications/Xcode.app/Contents/Developer", "/Applications/Xcode.app", preferences}},
		"the command line tools":            {"/Library/Developer/CommandLineTools", []string{"/Library/Developer/CommandLineTools", preferences}},
		"a name that only holds .app":       {"/opt/Xcode.appx/Developer", []string{"/opt/Xcode.appx/Developer", preferences}},
		"the nearest bundle of two bundles": {"/a.app/b.app/Developer", []string{"/a.app/b.app/Developer", "/a.app/b.app", preferences}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			before := sandbox.Plan{Read: []string{"/w"}, Write: []string{"/w", "/t"}, Domains: []string{"example.org"}, Network: true}

			plan, env := before.WithDeveloper(test.folder, "/t")

			want := before
			want.Developer, want.Read = test.folder, append([]string{"/w"}, test.reads...)
			assert.Equal(t, want, plan, "the read paths and the folder change, and no write path")
			assert.Equal(t, []string{"DEVELOPER_DIR=" + test.folder, "xcrun_db=/t/xcrun_db"}, env)
			assert.Equal(t, []string{"/w"}, before.Read, "the plan of the caller stays as it is")
		})
	}
}

func TestWithDeveloper_NoFolderLeavesThePlanAsItIsAndGivesNoVariable(t *testing.T) {
	t.Parallel()

	before := sandbox.Plan{Read: []string{"/w"}, Write: []string{"/t"}}

	plan, env := before.WithDeveloper("", "/t")

	assert.Equal(t, before, plan)
	assert.Empty(t, env)
}
