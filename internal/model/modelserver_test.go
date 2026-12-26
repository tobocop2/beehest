package model_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestParseBaseURL_TakesAnAddressWhosePortBeehestCanOpen(t *testing.T) {
	t.Parallel()

	for _, base := range []string{"http://127.0.0.1:18791", "http://localhost/v1", "http://[::1]:8080", "https://gateway.example.org/v1", "http://10.0.0.7:4000"} {
		_, err := model.ParseBaseURL(base)
		assert.NoError(t, err, base)
	}
}

func TestParseBaseURL_RefusesAnAddressAndQuotesNoPartOfIt(t *testing.T) {
	t.Parallel()

	for base, reason := range map[string]string{ //nolint:gosec // the passwords are made up, to show that a refusal quotes none
		"":                                   "http or https",
		"127.0.0.1:8080":                     "http or https",
		"ftp://secret-host":                  "http or https",
		"http://":                            "http or https",
		"http://${secret-host}:80":           "http or https",
		"http://user:secret-word@host":       "a user name, a password",
		"http://secret-host/v1?key=sk-value": "a query",
		"http://secret-host/v1?":             "a query",
		"http://secret-host/#frag":           "a fragment",
		"http://secret-host:0":               "from 1 to 65535",
		"http://secret-host:65536":           "from 1 to 65535",
		"http://0.0.0.0:8080":                "Write the host as 127.0.0.1",
		"http://LOCALHOST:8080":              "Write the host as 127.0.0.1",
		"http://127.1:8080":                  "Write the host as 127.0.0.1",
	} {
		_, err := model.ParseBaseURL(base)

		require.ErrorContains(t, err, reason, base)
		assert.NotContains(t, err.Error(), "secret-", base)
		assert.NotContains(t, err.Error(), "sk-value", base)
	}
}

func TestCheckKeyEnv_TakesOnlyTheNameOfASecretVariable(t *testing.T) {
	t.Parallel()

	require.NoError(t, model.CheckKeyEnv("LOCAL_MODEL_KEY"))
	require.NoError(t, model.CheckKeyEnv("GATEWAY_TOKEN"))

	for _, name := range []string{"sk-abc123456789", "HOME", "MODEL SERVER KEY", "sk_abc123456789"} {
		err := model.CheckKeyEnv(name)

		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), name)
	}

	for _, name := range []string{"GH_TOKEN", "GITLAB_TOKEN"} {
		require.ErrorContains(t, model.CheckKeyEnv(name), "no step gets this variable", name)
	}
}

func TestRunner_ARunnerWithNoModelServerHasTheTextItHadBefore(t *testing.T) {
	t.Parallel()

	text, err := json.Marshal(model.Runner{Name: "r", Agent: "claude", ConfigDir: "/c", Keychain: "k"})

	require.NoError(t, err)
	assert.Equal(t, `{"Name":"r","Agent":"claude","ConfigDir":"/c","Keychain":"k"}`, string(text)) //nolint:testifylint // the bytes of the text matter, not its meaning
}
