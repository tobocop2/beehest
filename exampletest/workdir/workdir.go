// Package workdir puts the test binary of an example in the folder that it checks.
package workdir

import (
	"errors"
	"flag"
	"os"
)

// Enter makes dir the working folder, for a call from TestMain before the tests run. go test records the files that a test reads against the folder of the package, and its record starts after TestMain, so a cached pass hides an edit of an example. Without the record go test caches no result.
func Enter(dir string) error {
	if !flag.Parsed() {
		flag.Parse()
	}

	return errors.Join(flag.Set("test.testlogfile", ""), os.Chdir(dir))
}
