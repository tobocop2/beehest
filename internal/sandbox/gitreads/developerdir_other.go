//go:build !darwin

package gitreads

// DeveloperFolder returns "" on a system with no developer folder of Apple.
func DeveloperFolder([]string) string { return "" }
