// Package gitbin names the git program and builds the arguments that turn its hooks off. Only the package gitexec and the packages below it import it.
package gitbin

import "github.com/tobocop2/beehest/internal/model"

// Name is the name of the git program.
const Name = "git"

// Args returns args with the setting that turns the hooks off in front of them.
func Args(args []string) []string {
	return append([]string{"-c", model.GitHooksOff}, args...)
}
