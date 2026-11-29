package jira

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func internalStore(site string) *Store {
	return &Store{set: Settings{Site: site, Email: "me@example.com"}, token: "tok-0123456789", client: newClient()}
}

func TestClient_ACallWithAnAddressThatCannotBeBuiltIsARefusalWithoutTheToken(t *testing.T) {
	t.Parallel()

	_, err := internalStore("https://acme.example\x7f").do(t.Context(), get("/myself", nil))

	require.ErrorContains(t, err, "cannot be built")
	assert.NotContains(t, err.Error(), "tok-0123456789")
}

func TestClient_ABodyThatCannotBeWrittenAsJSONIsARefusal(t *testing.T) {
	t.Parallel()

	_, err := internalStore("https://acme.example").do(t.Context(), post("/issue", make(chan int)))

	require.ErrorContains(t, err, "cannot be built")
}

func TestClient_ACallWithNoBodyHasTheEmptyBody(t *testing.T) {
	t.Parallel()

	body, err := get("/myself", nil).reader()

	require.NoError(t, err)
	assert.NotNil(t, body)
}
