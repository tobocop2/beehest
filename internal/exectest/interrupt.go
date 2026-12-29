package exectest

import (
	"os"
	"os/signal"
)

// TakeInterrupt makes the programs that the test starts get the default SIGINT, also when the test process was started with SIGINT ignored, as a script does
// for a program in the background. A shell that starts with a signal ignored cannot trap it, so a stand-in that answers SIGINT would never answer.
//
// The test process itself goes on as before: it drops each SIGINT that it gets.
func TakeInterrupt() {
	if signal.Ignored(os.Interrupt) {
		// Go sets a signal that it takes back to the default in each program that it starts.
		signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	}
}
