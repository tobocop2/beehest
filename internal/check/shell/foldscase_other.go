//go:build !linux && !darwin

package shell

// foldsCase answers yes on a platform where beehest does not ask the operating system: the checks then compare case-insensitively, which refuses more.
func foldsCase(string) bool { return true }
