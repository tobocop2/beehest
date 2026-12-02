package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestGateKeyDigest_IsFixedLengthStableAndEmptyForAnEmptyId(t *testing.T) {
	t.Parallel()

	digest := model.GateKeyDigest("a gate key id of any length, 0123456789")

	assert.Len(t, digest, 32)
	assert.Equal(t, digest, model.GateKeyDigest("a gate key id of any length, 0123456789"))
	assert.NotEqual(t, digest, model.GateKeyDigest("another id"))
	assert.Empty(t, model.GateKeyDigest(""))
}

func TestGatePassedDescription_CarriesTheDigestAndTheReaderFindsItAgain(t *testing.T) {
	t.Parallel()

	digest := model.GateKeyDigest("k")
	text := model.GatePassedDescription(digest)

	assert.Equal(t, "The gate passed on this head (key "+digest+").", text)
	assert.Equal(t, digest, model.DigestOfGateStatus(text))
	assert.LessOrEqual(t, len(text), 140, "GitHub accepts a description of 140 characters at most")
}

func TestDigestOfGateStatus_ADescriptionWithNoDigestOrAnotherShapeHasNone(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "The gate passed on this head.", model.GatePassedDescription(""))
	assert.Empty(t, model.DigestOfGateStatus("The gate passed on this head."))
	assert.Empty(t, model.DigestOfGateStatus("The gate passed on the union commit abc."))
	assert.Empty(t, model.DigestOfGateStatus("The gate passed on this head (key XYZ)."))
	assert.Empty(t, model.DigestOfGateStatus(""))
}
