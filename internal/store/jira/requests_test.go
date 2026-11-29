package jira_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store/jira"
	"github.com/tobocop2/beehest/internal/store/jira/jiratest"
)

func TestRequests_CarryBasicAuthOfTheEmailAndToken(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Add(finding())

	_, err := built.Item(t.Context(), item)
	require.NoError(t, err)

	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(jiratest.Email+":"+jiratest.Token))
	calls := fake.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, want, calls[0].Authorization)
	assert.Equal(t, "/rest/api/2/issue/PROJ-5", calls[0].Path)
}

func TestRequests_AWrongTokenIsARefusal(t *testing.T) {
	t.Parallel()

	fake := jiratest.NewServer(t, project)

	built, err := jira.New(settingsFor(fake.URL), "wrong-token")
	require.NoError(t, err)

	_, err = built.Item(t.Context(), item)

	require.ErrorContains(t, err, "answered 401")
	assert.NotContains(t, err.Error(), "wrong-token")
}

func TestRequests_NeverSendTheTokenToARedirectTarget(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32

	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(elsewhere.Close)

	fake, built := open(t)
	fake.Fault = &jiratest.Fault{Status: http.StatusFound, Header: http.Header{"Location": {elsewhere.URL + "/steal"}}}

	_, err := built.Item(t.Context(), item)

	require.ErrorContains(t, err, "answered 302")
	assert.Zero(t, hits.Load(), "the adapter does not follow a redirect")
}

func TestErrors_ANon2xxAnswerIsARefusalWithoutTheToken(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Fault = &jiratest.Fault{Status: http.StatusBadGateway, Body: "upstream echoed " + jiratest.Token + " in the page"}

	_, err := built.Item(t.Context(), item)

	require.ErrorContains(t, err, "answered 502")
	require.ErrorContains(t, err, "[REDACTED]")
	assert.NotContains(t, err.Error(), jiratest.Token)
}

func TestErrors_TheDetailOfAnAnswerIsCut(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Fault = &jiratest.Fault{Status: http.StatusBadGateway, Body: strings.Repeat("x", 1000)}

	_, err := built.Item(t.Context(), item)

	require.Error(t, err)
	assert.Less(t, len(err.Error()), 500)

	fake.Fault = &jiratest.Fault{Status: http.StatusBadGateway}

	_, err = built.Item(t.Context(), item)
	require.ErrorContains(t, err, "answered 502")
	assert.NotContains(t, err.Error(), ": ", "an answer with no text adds no detail")
}

func TestErrors_A429NamesTheRetryAfterWait(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Fault = &jiratest.Fault{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"17"}}}

	_, err := built.Item(t.Context(), item)

	require.ErrorContains(t, err, "answered 429")
	require.ErrorContains(t, err, `Retry after "17" seconds`)
}

func TestErrors_AnAnswerOfAnotherShapeIsRefused(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Fault = &jiratest.Fault{Status: http.StatusOK, Body: `["not", "an", "issue"]`}

	_, err := built.Item(t.Context(), item)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "answered")

	fake.Fault = &jiratest.Fault{Status: http.StatusOK, Body: `not json`}

	_, err = built.ItemList(t.Context(), "")
	require.Error(t, err)
}

func TestErrors_ACallThatCannotConnectIsARefusalWithoutTheToken(t *testing.T) {
	t.Parallel()

	fake, built := open(t)
	fake.Server.Close()

	_, err := built.Item(t.Context(), item)

	require.ErrorContains(t, err, "failed")
	assert.NotContains(t, err.Error(), jiratest.Token)
}

func TestNew_RefusesABlankSiteEmailProjectOrToken(t *testing.T) {
	t.Parallel()

	full := settingsFor("https://acme.atlassian.net")

	for name, test := range map[string]struct {
		change func(*jira.Settings)
		token  string
		want   string
	}{
		"a blank site":        {func(set *jira.Settings) { set.Site = " " }, "t", "the site is blank"},
		"a blank email":       {func(set *jira.Settings) { set.Email = "" }, "t", "the email is blank"},
		"a blank token":       {func(*jira.Settings) {}, " ", "the token is blank"},
		"a site with no host": {func(set *jira.Settings) { set.Site = "https://" }, "t", "not an address with a host"},
		"a bad project":       {func(set *jira.Settings) { set.Project = "proj" }, "t", "is not a key"},
		"a blank project":     {func(set *jira.Settings) { set.Project = "" }, "t", "is not a key"},
	} {
		set := full
		test.change(&set)

		_, err := jira.New(set, test.token)

		require.ErrorContains(t, err, test.want, name)
	}

	_, err := jira.New(full, "t")
	require.NoError(t, err)
}
