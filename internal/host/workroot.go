package host

import (
	"path"
	"strings"
)

// homePrefix starts a work root that lies under the login folder of the host.
const homePrefix = "~/"

// CleanWorkRoot says whether a configured work root is in clean form: empty, or a path that path.Clean leaves as it is,
// with an optional ~/ prefix. The status read and the jobs then name one folder.
func CleanWorkRoot(root string) bool {
	rest, home := strings.CutPrefix(root, homePrefix)
	if home {
		root = "/" + rest
	}

	return root == "" || path.Clean(root) == root
}
