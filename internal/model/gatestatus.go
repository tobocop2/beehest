package model

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// digestLength is the number of hexadecimal digits of a gate key digest.
const digestLength = 32

// ReviewApprovedDescription is the description of the beehest/review status. It names no login: the status stands for the head.
const ReviewApprovedDescription = "The review approved this head."

// gateKeyText matches the end of the description of a beehest/gate status that carries a gate key digest.
var gateKeyText = regexp.MustCompile(` \(key ([0-9a-f]{32})\)\.$`)

// GateKeyDigest returns the fixed-length digest of a gate key id, or an empty text for an empty id.
func GateKeyDigest(id string) string {
	if id == "" {
		return ""
	}

	sum := sha256.Sum256([]byte(id))

	return hex.EncodeToString(sum[:])[:digestLength]
}

// GatePassedDescription is the description of the beehest/gate status of a gate that passed on a head. A non-empty digest of the gate key ends it.
func GatePassedDescription(digest string) string {
	if digest == "" {
		return "The gate passed on this head."
	}

	return "The gate passed on this head (key " + digest + ")."
}

// DigestOfGateStatus returns the gate key digest that the description of a beehest/gate status carries, or an empty text when it carries none.
func DigestOfGateStatus(description string) string {
	found := gateKeyText.FindStringSubmatch(strings.TrimSpace(description))
	if found == nil {
		return ""
	}

	return found[1]
}
