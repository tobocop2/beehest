//go:build !linux

package shell

// FolderTypeListed answers that the type is known: macOS asks the volume, so no type is unknown.
func FolderTypeListed(string) (int64, bool) { return 0, true }
