package gitreads

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A folder inside an .app bundle opens the bundle too, and every folder opens the preferences file.
func TestDeveloperReads_AFolderInABundleOpensTheBundleAndEveryFolderOpensThePreferences(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"/Applications/Xcode.app/Contents/Developer", "/Applications/Xcode.app", xcodePreferences},
		DeveloperReads("/Applications/Xcode.app/Contents/Developer"))
	assert.Equal(t, []string{"/Library/Developer/CommandLineTools", xcodePreferences}, DeveloperReads("/Library/Developer/CommandLineTools"))
	assert.Equal(t, []string{"/opt/Xcode.appx/Developer", xcodePreferences}, DeveloperReads("/opt/Xcode.appx/Developer"), "a name that only holds .app is no bundle")
	assert.Equal(t, []string{"/a.app/Contents/Developer", "/a.app", xcodePreferences}, DeveloperReads("/a.app/Contents/Developer"), "the nearest bundle above the folder")
	assert.Nil(t, DeveloperReads(""), "no developer folder opens nothing")
}

// The command env names the developer folder and keeps the cache of xcrun inside the temporary folder.
func TestDeveloperEnv_NamesTheFolderAndKeepsTheCacheInTheTemporaryFolder(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"DEVELOPER_DIR=/d", "xcrun_db=" + filepath.Join("/t", "xcrun_db")}, DeveloperEnv("/d", "/t"))
	assert.Nil(t, DeveloperEnv("", "/t"))
}
