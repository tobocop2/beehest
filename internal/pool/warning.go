package pool

import (
	"strings"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// Warning says what a person must know about the limits of one login now: each window at or over its cap, or that the usage cannot be read.
// It is empty for a login whose every capped window is under its cap.
func Warning(login string, reading model.Reading, caps config.Pool) string {
	usage, known := reading.Usage()
	if !known {
		return "cannot read the usage of login " + login + ", so beehest cannot say whether it is under its limits: " + reading.Reason()
	}

	var over []string
	for _, window := range OverCap(usage, caps) {
		over = append(over, usageWait(login, window, caps).Text())
	}

	return strings.Join(over, ". ")
}
