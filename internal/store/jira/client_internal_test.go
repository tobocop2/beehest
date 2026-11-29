package jira

import (
	"errors"
	"net/http"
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

type cutBody struct{}

func (cutBody) Read([]byte) (int, error) { return 0, errors.New("cut tok-0123456789") }

func (cutBody) Close() error { return nil }

type cutTransport struct{}

func (cutTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: cutBody{}}, nil
}

func TestClient_AnAnswerThatIsCutIsARefusalWithoutTheToken(t *testing.T) {
	t.Parallel()

	built := internalStore("https://acme.example")
	built.client = &http.Client{Transport: cutTransport{}}

	_, err := built.do(t.Context(), get("/myself", nil))

	require.ErrorContains(t, err, "answer cannot be read")
	assert.NotContains(t, err.Error(), "tok-0123456789")
}

func TestClient_ACallWithNoBodyHasTheEmptyBody(t *testing.T) {
	t.Parallel()

	body, err := get("/myself", nil).reader()

	require.NoError(t, err)
	assert.NotNil(t, body)
}
