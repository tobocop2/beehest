package proc

// LookFirst returns the first of the programs names that the folders of path hold.
func LookFirst(names []string, path string) (string, error) {
	var err error

	for _, name := range names {
		var binary string

		if binary, err = LookPath(name, path); err == nil {
			return binary, nil
		}
	}

	return "", err
}
