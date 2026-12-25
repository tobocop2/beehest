package gitexectest_test

import (
	"os"
	"testing"

	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
)

func TestMain(m *testing.M) { os.Exit(gitexectest.Main(m)) }
