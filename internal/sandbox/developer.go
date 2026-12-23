package sandbox

import (
	"path/filepath"
	"slices"
	"strings"
)

const (
	// xcodePreferences is the file that xcrun reads for the license check of Xcode.
	xcodePreferences = "/Library/Preferences/com.apple.dt.Xcode.plist"
	// xcrunCache is the name of the cache file of xcrun in the temporary folder of a command.
	xcrunCache   = "xcrun_db"
	bundleSuffix = ".app"
)

// WithDeveloper returns the plan under which the shims of Apple in /usr/bin run, and the variables that its command needs for them. The plan also reads the
// developer folder, the .app bundle that holds it (Xcode) and the preferences file, and it writes nothing more. The variables name the folder and keep the cache
// of xcrun in tmp, a folder that the plan already writes. The caller puts them after every other variable, because the last value of a name wins.
// An empty folder leaves the plan as it is and gives no variable.
func (p Plan) WithDeveloper(folder, tmp string) (Plan, []string) {
	if folder == "" {
		return p, nil
	}

	p.Developer = folder
	p.Read = slices.Concat(p.Read, []string{folder}, bundleOf(folder), []string{xcodePreferences})

	return p, []string{"DEVELOPER_DIR=" + folder, "xcrun_db=" + filepath.Join(tmp, xcrunCache)}
}

// bundleOf returns the nearest .app bundle that is or holds folder, or nothing.
func bundleOf(folder string) []string {
	for dir := folder; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if strings.HasSuffix(dir, bundleSuffix) {
			return []string{dir}
		}
	}

	return nil
}
